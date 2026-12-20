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
const stopSQL = `
	UPDATE time_entries
	SET duration_seconds = duration_seconds + GREATEST(0, FLOOR(EXTRACT(EPOCH FROM ($1::timestamptz - started_at))))::int,
	    started_at = NULL
	WHERE started_at IS NOT NULL`

// Running returns the running timer, or nil when there is none.
func Running(ctx context.Context, db *sql.DB) (*Entry, error) {
	e, err := scanEntry(db.QueryRowContext(ctx, entrySelect+`WHERE t.started_at IS NOT NULL`))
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
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext('ledger.timer'))`); err != nil {
		return uuid.Nil, fmt.Errorf("start timer: %w", err)
	}
	if _, err := tx.ExecContext(ctx, stopSQL, now); err != nil {
		return uuid.Nil, fmt.Errorf("start timer: %w", err)
	}
	var id uuid.UUID
	err = tx.QueryRowContext(ctx, `
		INSERT INTO time_entries (client_id, project_id, work_date, started_at, note)
		VALUES ($1, $2, $3, $4, $5) RETURNING id`,
		in.ClientID, nullable(in.ProjectID), dates.Today(now, loc), now, note).Scan(&id)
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
	return timerChange(ctx, db, id, stopSQL+` AND id = $2`, now, id)
}

// Discard deletes the running timer id.
func Discard(ctx context.Context, db *sql.DB, id uuid.UUID) error {
	return timerChange(ctx, db, id,
		`DELETE FROM time_entries WHERE id = $1 AND started_at IS NOT NULL AND invoice_line_id IS NULL`, id)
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
