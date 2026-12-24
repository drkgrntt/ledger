package timetracking

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"ledger/internal/apperr"
	"ledger/internal/dates"
	"ledger/internal/importer"
	"ledger/internal/orgctx"
)

// maxImportSeconds is a sanity bound: 100 days in one entry is a typo.
const maxImportSeconds = 100 * 24 * 3600

// ImportInput is a finished time entry from another system. Running timers are
// not imported.
type ImportInput struct {
	ClientExternalID  string
	ProjectExternalID string // empty: no project
	WorkDate          dates.Date
	DurationSeconds   int64
	Note              string
	Billable          bool
	// InvoiceExternalID and LinePosition name the invoice line that billed this
	// entry, which locks it. Empty means unbilled.
	InvoiceExternalID string
	LinePosition      int
}

// Import creates or updates a time entry. started_at stays NULL, so the entry
// is never mistaken for the running timer.
func Import(ctx context.Context, db importer.DBTX, in ImportInput, source, externalID string, raw []byte) (uuid.UUID, importer.Outcome, error) {
	in.Note = strings.TrimSpace(in.Note)
	switch {
	case in.DurationSeconds < 0 || in.DurationSeconds > maxImportSeconds:
		return uuid.Nil, 0, apperr.Invalid("An imported time entry has an invalid duration.")
	case in.WorkDate.IsZero() || in.WorkDate.Time().Year() < 1900 || in.WorkDate.Time().Year() > 2100:
		return uuid.Nil, 0, apperr.Invalid("An imported time entry needs a valid date.")
	case len(in.Note) > 20*2000:
		return uuid.Nil, 0, apperr.Invalid("An imported time entry note is too long.")
	case source == "" || externalID == "":
		return uuid.Nil, 0, apperr.Invalid("An imported time entry needs a source and an id.")
	}
	org, err := orgctx.From(ctx)
	if err != nil {
		return uuid.Nil, 0, err
	}
	user, err := orgctx.UserFrom(ctx)
	if err != nil {
		return uuid.Nil, 0, err
	}
	one := func(query string, args ...any) (uuid.NullUUID, error) {
		var id uuid.UUID
		err := db.QueryRowContext(ctx, query, args...).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return uuid.NullUUID{}, fmt.Errorf("time entry %s refers to something that was not imported", externalID)
		}
		return uuid.NullUUID{UUID: id, Valid: true}, err
	}
	client, err := one(`SELECT id FROM clients WHERE org_id = $3 AND source = $1 AND external_id = $2`, source, in.ClientExternalID, org)
	if err != nil {
		return uuid.Nil, 0, fmt.Errorf("find client: %w", err)
	}
	var project, line uuid.NullUUID
	if in.ProjectExternalID != "" {
		if project, err = one(`SELECT id FROM projects WHERE org_id = $3 AND source = $1 AND external_id = $2`, source, in.ProjectExternalID, org); err != nil {
			return uuid.Nil, 0, fmt.Errorf("find project: %w", err)
		}
	}
	if in.InvoiceExternalID != "" {
		line, err = one(`
			SELECT l.id FROM invoice_lines l JOIN invoices i ON i.id = l.invoice_id AND i.org_id = l.org_id
			WHERE i.org_id = $4 AND l.org_id = $4 AND i.source = $1 AND i.external_id = $2 AND l.position = $3`,
			source, in.InvoiceExternalID, in.LinePosition, org)
		if err != nil {
			return uuid.Nil, 0, fmt.Errorf("find invoice line: %w", err)
		}
	}
	id, out, err := importer.Upsert(ctx, db, "time_entries", source, externalID, `
		INSERT INTO time_entries (client_id, project_id, work_date, duration_seconds, note, billable,
		                          invoice_line_id, source, external_id, source_data, org_id, user_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10::jsonb, $11, $12)
		ON CONFLICT (org_id, source, external_id) DO UPDATE
		SET client_id = excluded.client_id, project_id = excluded.project_id, work_date = excluded.work_date,
		    duration_seconds = excluded.duration_seconds, note = excluded.note, billable = excluded.billable,
		    invoice_line_id = excluded.invoice_line_id, source_data = excluded.source_data
		WHERE (time_entries.client_id, time_entries.project_id, time_entries.work_date,
		       time_entries.duration_seconds, time_entries.note, time_entries.billable,
		       time_entries.invoice_line_id, time_entries.source_data)
		      IS DISTINCT FROM (excluded.client_id, excluded.project_id, excluded.work_date,
		       excluded.duration_seconds, excluded.note, excluded.billable,
		       excluded.invoice_line_id, excluded.source_data)
		RETURNING id, (xmax = 0)`,
		client, project, in.WorkDate, in.DurationSeconds, in.Note, in.Billable, line, source, externalID, importer.JSON(raw), org, user)
	if err != nil {
		return uuid.Nil, 0, fmt.Errorf("import time entry: %w", err)
	}
	return id, out, nil
}
