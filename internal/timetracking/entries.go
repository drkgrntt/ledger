// Package timetracking holds the time entry and timer rules.
package timetracking

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"ledger/internal/apperr"
	"ledger/internal/dates"
	"ledger/internal/orgctx"
)

// Entry is one block of work.
type Entry struct {
	ID              uuid.UUID
	ClientID        uuid.UUID
	ClientName      string
	ProjectID       uuid.UUID // uuid.Nil: no project
	ProjectName     string
	WorkDate        dates.Date
	DurationSeconds int64
	StartedAt       *time.Time // set only while the timer runs
	Note            string
	Billable        bool
	InvoiceLineID   uuid.UUID // uuid.Nil: not invoiced
	RateCents       int64     // effective hourly rate: project's, else client's
	// LoggedBy is the part of the person's email before "@". "" when the org has
	// only one member, so there is nobody to tell apart.
	LoggedBy string
}

// Running reports whether the timer is on.
func (e Entry) Running() bool { return e.StartedAt != nil }

// Locked reports whether the entry is on an invoice.
func (e Entry) Locked() bool { return e.InvoiceLineID != uuid.Nil }

// Elapsed is the entry's total seconds as of now, including a running timer.
func (e Entry) Elapsed(now time.Time) int64 {
	if e.StartedAt == nil {
		return e.DurationSeconds
	}
	return e.DurationSeconds + max(0, int64(now.Sub(*e.StartedAt)/time.Second))
}

// EntryInput is what the user can set on an entry.
type EntryInput struct {
	ClientID        uuid.UUID
	ProjectID       uuid.UUID // uuid.Nil: no project
	WorkDate        dates.Date
	DurationSeconds int64
	Note            string
	Billable        bool
}

var (
	errLocked  = apperr.Invalid("This time is on an invoice and cannot be changed.")
	errRunning = apperr.Invalid("The timer is still running. Stop or discard it first.")
)

const rateSQL = `COALESCE(p.rate_cents, c.default_rate_cents)`

// Joins name the org from both sides: the SQL lint counts one filter per table.
const from = `
	FROM time_entries t
	JOIN clients c ON c.id = t.client_id AND c.org_id = t.org_id
	LEFT JOIN projects p ON p.id = t.project_id AND p.org_id = t.org_id AND t.org_id = p.org_id `

const entrySelect = `
	SELECT t.id, t.client_id, c.name, t.project_id, COALESCE(p.name, ''), t.work_date,
	       t.duration_seconds, t.started_at, t.note, t.billable, t.invoice_line_id, ` + rateSQL + `,
	       CASE WHEN (SELECT COUNT(*) FROM memberships m WHERE m.org_id = t.org_id) > 1
	            THEN COALESCE(split_part(u.email, '@', 1), '') ELSE '' END` + from + `
	LEFT JOIN users u ON u.id = t.user_id `

func scanEntry(row interface{ Scan(...any) error }) (Entry, error) {
	var e Entry
	var project, line uuid.NullUUID
	err := row.Scan(&e.ID, &e.ClientID, &e.ClientName, &project, &e.ProjectName, &e.WorkDate,
		&e.DurationSeconds, &e.StartedAt, &e.Note, &e.Billable, &line, &e.RateCents, &e.LoggedBy)
	e.ProjectID, e.InvoiceLineID = project.UUID, line.UUID
	return e, err
}

// Get returns one entry.
func Get(ctx context.Context, db *sql.DB, id uuid.UUID) (Entry, error) {
	org, err := orgctx.From(ctx)
	if err != nil {
		return Entry{}, err
	}
	e, err := scanEntry(db.QueryRowContext(ctx, entrySelect+`WHERE t.id = $1 AND t.org_id = $2`, id, org))
	if errors.Is(err, sql.ErrNoRows) {
		return Entry{}, apperr.ErrNotFound
	}
	if err != nil {
		return Entry{}, fmt.Errorf("get time entry: %w", err)
	}
	return e, nil
}

func cleanNote(s string) (string, error) {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n"))
	if !utf8.ValidString(s) || strings.ContainsRune(s, 0) {
		return "", apperr.Invalid("Note contains characters that cannot be saved.")
	}
	if utf8.RuneCountInString(s) > 2000 {
		return "", apperr.Invalid("Note is too long (2000 characters at most).")
	}
	return s, nil
}

type queryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func nullable(id uuid.UUID) uuid.NullUUID {
	return uuid.NullUUID{UUID: id, Valid: id != uuid.Nil}
}

// checkRefs verifies the client and project of a new or changed entry. Archived
// ones are refused unless old already refers to them.
func checkRefs(ctx context.Context, db queryer, clientID, projectID uuid.UUID, old Entry) error {
	if clientID == uuid.Nil {
		return apperr.Invalid("Choose a client.")
	}
	org, err := orgctx.From(ctx)
	if err != nil {
		return err
	}
	var archived bool
	err = db.QueryRowContext(ctx, `SELECT archived_at IS NOT NULL FROM clients WHERE id = $1 AND org_id = $2`, clientID, org).Scan(&archived)
	if errors.Is(err, sql.ErrNoRows) {
		return apperr.ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("check client: %w", err)
	}
	if archived && clientID != old.ClientID {
		return apperr.Invalid("That client is archived.")
	}
	if projectID == uuid.Nil {
		return nil
	}
	var owner uuid.UUID
	err = db.QueryRowContext(ctx, `SELECT client_id, archived_at IS NOT NULL FROM projects WHERE id = $1 AND org_id = $2`, projectID, org).
		Scan(&owner, &archived)
	if errors.Is(err, sql.ErrNoRows) {
		return apperr.ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("check project: %w", err)
	}
	if owner != clientID {
		return apperr.Invalid("That project belongs to a different client.")
	}
	if archived && projectID != old.ProjectID {
		return apperr.Invalid("That project is archived.")
	}
	return nil
}

func (in EntryInput) clean() (EntryInput, error) {
	if in.WorkDate.IsZero() {
		return in, apperr.Invalid("Enter a date.")
	}
	if in.DurationSeconds < 0 || in.DurationSeconds > MaxDuration {
		return in, apperr.Invalid("Duration must be between 0 and 24 hours.")
	}
	var err error
	in.Note, err = cleanNote(in.Note)
	return in, err
}

// Create logs time by hand.
func Create(ctx context.Context, db *sql.DB, in EntryInput) (uuid.UUID, error) {
	in, err := in.clean()
	if err != nil {
		return uuid.Nil, err
	}
	if err := checkRefs(ctx, db, in.ClientID, in.ProjectID, Entry{}); err != nil {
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
	var id uuid.UUID
	err = db.QueryRowContext(ctx, `
		INSERT INTO time_entries (org_id, user_id, client_id, project_id, work_date, duration_seconds, note, billable)
		VALUES ($7, $8, $1, $2, $3, $4, $5, $6) RETURNING id`,
		in.ClientID, nullable(in.ProjectID), in.WorkDate, in.DurationSeconds, in.Note, in.Billable, org, user).Scan(&id)
	if err != nil {
		return uuid.Nil, fmt.Errorf("create time entry: %w", err)
	}
	return id, nil
}

// Update changes a stopped, uninvoiced entry.
func Update(ctx context.Context, db *sql.DB, id uuid.UUID, in EntryInput) error {
	old, err := Get(ctx, db, id)
	if err != nil {
		return err
	}
	// Say why the entry cannot change before complaining about the input.
	if err := editable(old); err != nil {
		return err
	}
	if in, err = in.clean(); err != nil {
		return err
	}
	if err := checkRefs(ctx, db, in.ClientID, in.ProjectID, old); err != nil {
		return err
	}
	org, err := orgctx.From(ctx)
	if err != nil {
		return err
	}
	// The WHERE clause, not the check above, is what holds against an invoice
	// being created at the same moment.
	return changeOne(ctx, db, id, `
		UPDATE time_entries
		SET client_id = $2, project_id = $3, work_date = $4, duration_seconds = $5, note = $6, billable = $7
		WHERE id = $1 AND org_id = $8 AND invoice_line_id IS NULL AND started_at IS NULL`,
		id, in.ClientID, nullable(in.ProjectID), in.WorkDate, in.DurationSeconds, in.Note, in.Billable, org)
}

// Delete removes a stopped, uninvoiced entry.
func Delete(ctx context.Context, db *sql.DB, id uuid.UUID) error {
	org, err := orgctx.From(ctx)
	if err != nil {
		return err
	}
	return changeOne(ctx, db, id,
		`DELETE FROM time_entries WHERE id = $1 AND org_id = $2 AND invoice_line_id IS NULL AND started_at IS NULL`, id, org)
}

func editable(e Entry) error {
	switch {
	case e.Locked():
		return errLocked
	case e.Running():
		return errRunning
	}
	return nil
}

// changeOne runs a guarded statement and, if it matched nothing, says why.
func changeOne(ctx context.Context, db *sql.DB, id uuid.UUID, query string, args ...any) error {
	res, err := db.ExecContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("change time entry: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("change time entry: %w", err)
	}
	if n > 0 {
		return nil
	}
	e, err := Get(ctx, db, id)
	if err != nil {
		return err
	}
	if err := editable(e); err != nil {
		return err
	}
	return apperr.Invalid("The entry changed while saving. Try again.")
}

// PageSize is how many entries List returns at a time.
const PageSize = 100

// Filter selects entries by work date, both ends included.
type Filter struct {
	From, To dates.Date
	ClientID uuid.UUID // uuid.Nil: all clients
	Page     int       // from 1
}

func (f Filter) check() error {
	if f.From.IsZero() || f.To.IsZero() {
		return apperr.Invalid("Choose a start and end date.")
	}
	if f.From.After(f.To) {
		return apperr.Invalid("The start date is after the end date.")
	}
	return nil
}

// filterWhere is $1..$3; callers add $4 as the org.
const filterWhere = `WHERE t.org_id = $4 AND t.work_date BETWEEN $1 AND $2 AND ($3::uuid IS NULL OR t.client_id = $3) `

// List returns one page of entries, newest first, and whether more follow.
func List(ctx context.Context, db *sql.DB, f Filter) ([]Entry, bool, error) {
	if err := f.check(); err != nil {
		return nil, false, err
	}
	org, err := orgctx.From(ctx)
	if err != nil {
		return nil, false, err
	}
	page := min(max(f.Page, 1), 1_000_000)
	rows, err := db.QueryContext(ctx, entrySelect+filterWhere+`
		ORDER BY t.work_date DESC, t.created_at DESC, t.id
		LIMIT $5 OFFSET $6`,
		f.From, f.To, nullable(f.ClientID), org, PageSize+1, (page-1)*PageSize)
	if err != nil {
		return nil, false, fmt.Errorf("list time entries: %w", err)
	}
	defer rows.Close()
	var out []Entry
	for rows.Next() {
		e, err := scanEntry(rows)
		if err != nil {
			return nil, false, fmt.Errorf("list time entries: %w", err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("list time entries: %w", err)
	}
	if len(out) > PageSize {
		return out[:PageSize], true, nil
	}
	return out, false, nil
}

// Totals sums everything a Filter matches, across all pages.
type Totals struct {
	Seconds         int64
	BillableSeconds int64
	UnbilledCents   int64 // billable, stopped and not invoiced; rounded per entry
}

// Sum returns the totals for f. A running timer counts only once stopped.
func Sum(ctx context.Context, db *sql.DB, f Filter) (Totals, error) {
	var t Totals
	if err := f.check(); err != nil {
		return t, err
	}
	org, err := orgctx.From(ctx)
	if err != nil {
		return t, err
	}
	err = db.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(t.duration_seconds) FILTER (WHERE t.started_at IS NULL), 0),
		       COALESCE(SUM(t.duration_seconds) FILTER (WHERE t.started_at IS NULL AND t.billable), 0),
		       COALESCE(SUM(ROUND(t.duration_seconds::numeric * `+rateSQL+` / 3600))
		                FILTER (WHERE t.started_at IS NULL AND t.billable AND t.invoice_line_id IS NULL), 0)::bigint
		`+from+filterWhere,
		f.From, f.To, nullable(f.ClientID), org).Scan(&t.Seconds, &t.BillableSeconds, &t.UnbilledCents)
	if err != nil {
		return Totals{}, fmt.Errorf("sum time entries: %w", err)
	}
	return t, nil
}
