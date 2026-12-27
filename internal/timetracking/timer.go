package timetracking

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"ledger/internal/apperr"
	"ledger/internal/dates"
	"ledger/internal/orgctx"
)

// StartInput is what a new timer is for.
type StartInput struct {
	ClientID  uuid.UUID
	ProjectID uuid.UUID // uuid.Nil: no project
	Note      string
}

var errNotRunning = apperr.Invalid("That timer is no longer running.")

// stopSQL adds the elapsed whole seconds. It is not capped at 24 hours, so a
// forgotten timer shows what was measured.
// stopSQL takes now as $1, the org as $2 and the user as $3: a timer belongs to
// one person, so stopping never touches a colleague's.
const stopSQL = `
	UPDATE time_entries
	SET duration_seconds = duration_seconds + GREATEST(0, FLOOR(EXTRACT(EPOCH FROM ($1::timestamptz - started_at))))::int,
	    started_at = NULL
	WHERE org_id = $2 AND user_id = $3 AND started_at IS NOT NULL`

// Running returns the running timer of the person working, or nil.
func Running(ctx context.Context, db *sql.DB) (*Entry, error) {
	org, err := orgctx.From(ctx)
	if err != nil {
		return nil, err
	}
	user, err := orgctx.UserFrom(ctx)
	if err != nil {
		return nil, err
	}
	e, err := scanEntry(db.QueryRowContext(ctx,
		entrySelect+`WHERE t.org_id = $1 AND t.user_id = $2 AND t.started_at IS NOT NULL`, org, user))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("running timer: %w", err)
	}
	return &e, nil
}

// Start stops any running timer and starts a new one, atomically. The work date
// is today in loc.
func Start(ctx context.Context, db *sql.DB, in StartInput, now time.Time, loc *time.Location) (uuid.UUID, error) {
	note, err := cleanNote(in.Note)
	if err != nil {
		return uuid.Nil, err
	}
	org, err := orgctx.From(ctx)
	if err != nil {
		return uuid.Nil, err
	}
	user, err := orgctx.UserFrom(ctx)
	if err != nil {
		return uuid.Nil, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return uuid.Nil, fmt.Errorf("start timer: %w", err)
	}
	defer tx.Rollback()

	if err := checkRefs(ctx, tx, in.ClientID, in.ProjectID, Entry{}); err != nil {
		return uuid.Nil, err
	}
	// Without this, two starts at once would both find nothing to stop and one
	// would fail on the one-running index.
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext('ledger.timer:' || $1::text || ':' || $2::text))`, org, user); err != nil {
		return uuid.Nil, fmt.Errorf("start timer: %w", err)
	}
	if _, err := tx.ExecContext(ctx, stopSQL, now, org, user); err != nil {
		return uuid.Nil, fmt.Errorf("start timer: %w", err)
	}
	var id uuid.UUID
	err = tx.QueryRowContext(ctx, `
		INSERT INTO time_entries (org_id, user_id, client_id, project_id, work_date, started_at, note)
		VALUES ($6, $7, $1, $2, $3, $4, $5) RETURNING id`,
		in.ClientID, nullable(in.ProjectID), dates.Today(now, loc), now, note, org, user).Scan(&id)
	if err != nil {
		return uuid.Nil, fmt.Errorf("start timer: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return uuid.Nil, fmt.Errorf("start timer: %w", err)
	}
	return id, nil
}

// Stop ends the running timer id. Naming it keeps a stale page from stopping a
// newer timer.
func Stop(ctx context.Context, db *sql.DB, id uuid.UUID, now time.Time) error {
	org, err := orgctx.From(ctx)
	if err != nil {
		return err
	}
	user, err := orgctx.UserFrom(ctx)
	if err != nil {
		return err
	}
	return timerChange(ctx, db, id, stopSQL+` AND id = $4`, now, org, user, id)
}

// StopUsersTimer stops user's running timer in org inside tx, the same way Stop
// does, and reports whether there was one. It is for a person who is leaving the
// org: nobody else could stop it for them.
func StopUsersTimer(ctx context.Context, tx *sql.Tx, org, user uuid.UUID, now time.Time) (bool, error) {
	res, err := tx.ExecContext(ctx, stopSQL, now, org, user)
	if err != nil {
		return false, fmt.Errorf("stop timer: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("stop timer: %w", err)
	}
	return n > 0, nil
}

// Discard deletes the running timer id.
func Discard(ctx context.Context, db *sql.DB, id uuid.UUID) error {
	org, err := orgctx.From(ctx)
	if err != nil {
		return err
	}
	user, err := orgctx.UserFrom(ctx)
	if err != nil {
		return err
	}
	return timerChange(ctx, db, id,
		`DELETE FROM time_entries WHERE id = $1 AND org_id = $2 AND user_id = $3 AND started_at IS NOT NULL AND invoice_line_id IS NULL`,
		id, org, user)
}

func timerChange(ctx context.Context, db *sql.DB, id uuid.UUID, query string, args ...any) error {
	res, err := db.ExecContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("timer: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("timer: %w", err)
	}
	if n > 0 {
		return nil
	}
	if _, err := Get(ctx, db, id); err != nil {
		return err
	}
	return errNotRunning
}
