// Package otherincome holds money received that is not a payment on an invoice.
// The profit and loss counts it as income on the day it was received.
package otherincome

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"ledger/internal/apperr"
	"ledger/internal/dates"
	"ledger/internal/importer"
	"ledger/internal/orgctx"
)

// Income is one row.
type Income struct {
	ID          uuid.UUID
	ReceivedOn  dates.Date
	AmountCents int64
	Payer       string
	Category    string
	Method      string
	Note        string
}

// Input is what a person (or the importer) supplies.
type Input struct {
	ReceivedOn  dates.Date
	AmountCents int64
	Payer       string
	Category    string
	Method      string
	Note        string
}

func (in Input) clean() (Input, error) {
	in.Payer, in.Category = strings.TrimSpace(in.Payer), strings.TrimSpace(in.Category)
	in.Method, in.Note = strings.TrimSpace(in.Method), strings.TrimSpace(in.Note)
	if in.ReceivedOn.IsZero() || in.ReceivedOn.Time().Year() < 1900 || in.ReceivedOn.Time().Year() > 2100 {
		return in, apperr.Invalid("Enter the date the money was received.")
	}
	if in.AmountCents == 0 {
		return in, apperr.Invalid("Enter an amount.")
	}
	return in, nil
}

// Create adds one row.
func Create(ctx context.Context, db *sql.DB, in Input) (uuid.UUID, error) {
	in, err := in.clean()
	if err != nil {
		return uuid.Nil, err
	}
	org, err := orgctx.From(ctx)
	if err != nil {
		return uuid.Nil, err
	}
	var id uuid.UUID
	err = db.QueryRowContext(ctx, `
		INSERT INTO other_income (org_id, received_on, amount_cents, payer, category, method, note)
		VALUES ($7, $1, $2, $3, $4, $5, $6) RETURNING id`,
		in.ReceivedOn, in.AmountCents, in.Payer, in.Category, in.Method, in.Note, org).Scan(&id)
	if err != nil {
		return uuid.Nil, fmt.Errorf("create other income: %w", err)
	}
	return id, nil
}

// Import adds a row from another system once: running it again with the same
// source and externalID changes nothing and reports created = false. raw is the
// original record as JSON.
func Import(ctx context.Context, db importer.DBTX, in Input, source, externalID string, raw []byte) (created bool, err error) {
	in, err = in.clean()
	if err != nil {
		return false, err
	}
	if source == "" || externalID == "" {
		return false, apperr.Invalid("An imported row needs a source and an id.")
	}
	org, err := orgctx.From(ctx)
	if err != nil {
		return false, err
	}
	res, err := db.ExecContext(ctx, `
		INSERT INTO other_income (org_id, received_on, amount_cents, payer, category, method, note, source, external_id, source_data)
		VALUES ($10, $1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (org_id, source, external_id) DO NOTHING`,
		in.ReceivedOn, in.AmountCents, in.Payer, in.Category, in.Method, in.Note, source, externalID, nullJSON(raw), org)
	if err != nil {
		return false, fmt.Errorf("import other income: %w", err)
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func nullJSON(b []byte) any {
	if len(b) == 0 {
		return nil
	}
	return string(b)
}

// List returns the rows received from..to inclusive, newest first. At most limit
// rows come back; total covers every match.
func List(ctx context.Context, db *sql.DB, from, to dates.Date, limit int) (items []Income, totalCents int64, err error) {
	if limit < 1 || limit > 1000 {
		limit = 1000
	}
	org, err := orgctx.From(ctx)
	if err != nil {
		return nil, 0, err
	}
	rows, err := db.QueryContext(ctx, `
		SELECT id, received_on, amount_cents, payer, category, method, note
		FROM other_income WHERE org_id = $4 AND received_on BETWEEN $1 AND $2
		ORDER BY received_on DESC, created_at DESC, id LIMIT $3`, from, to, limit, org)
	if err != nil {
		return nil, 0, fmt.Errorf("list other income: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var i Income
		if err := rows.Scan(&i.ID, &i.ReceivedOn, &i.AmountCents, &i.Payer, &i.Category, &i.Method, &i.Note); err != nil {
			return nil, 0, fmt.Errorf("list other income: %w", err)
		}
		items = append(items, i)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	err = db.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(amount_cents), 0)::bigint FROM other_income WHERE org_id = $3 AND received_on BETWEEN $1 AND $2`,
		from, to, org).Scan(&totalCents)
	if err != nil {
		return nil, 0, fmt.Errorf("sum other income: %w", err)
	}
	return items, totalCents, nil
}
