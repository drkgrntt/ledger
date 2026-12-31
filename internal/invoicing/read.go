package invoicing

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

const pageSize = 50

// Joins name the org from both sides: the SQL lint counts one filter per table.
const selectInvoice = `
	SELECT i.id, i.client_id, c.name, i.number, i.status, i.issued_on, i.due_on,
		i.subtotal_cents, i.tax_cents, i.total_cents, p.paid, i.notes, i.sent_at,
		COALESCE(i.source, '')
	FROM invoices i
	JOIN clients c ON c.id = i.client_id AND c.org_id = i.org_id AND i.org_id = c.org_id
	CROSS JOIN LATERAL (
		SELECT COALESCE(SUM(amount_cents), 0)::bigint AS paid
		FROM payments WHERE invoice_id = i.id AND org_id = i.org_id
	) p`

func scanInvoice(row interface{ Scan(...any) error }) (Invoice, error) {
	var v Invoice
	err := row.Scan(&v.ID, &v.ClientID, &v.ClientName, &v.Number, &v.Status, &v.IssuedOn, &v.DueOn,
		&v.SubtotalCents, &v.TaxCents, &v.TotalCents, &v.PaidCents, &v.Notes, &v.SentAt, &v.Source)
	return v, err
}

type querier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// maxRows bounds the per-invoice queries, well above maxLines so that imported
// invoices are not cut short.
const maxRows = 5000

func loadLines(ctx context.Context, q querier, invoiceID uuid.UUID) ([]Line, error) {
	org, err := orgctx.From(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := q.QueryContext(ctx, `
		SELECT id, description, quantity::text, unit_cents, amount_cents, tax_name, tax_rate::text
		FROM invoice_lines WHERE invoice_id = $1 AND org_id = $3
		ORDER BY position, created_at, id LIMIT $2`, invoiceID, maxRows, org)
	if err != nil {
		return nil, fmt.Errorf("list lines: %w", err)
	}
	defer rows.Close()
	var out []Line
	for rows.Next() {
		var l Line
		if err := rows.Scan(&l.ID, &l.Description, &l.Quantity, &l.UnitCents, &l.AmountCents,
			&l.TaxName, &l.TaxRate); err != nil {
			return nil, fmt.Errorf("list lines: %w", err)
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func loadPayments(ctx context.Context, q querier, invoiceID uuid.UUID) ([]Payment, error) {
	org, err := orgctx.From(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := q.QueryContext(ctx, `
		SELECT id, amount_cents, paid_on, method, note
		FROM payments WHERE invoice_id = $1 AND org_id = $3
		ORDER BY paid_on, created_at, id LIMIT $2`, invoiceID, maxRows, org)
	if err != nil {
		return nil, fmt.Errorf("list payments: %w", err)
	}
	defer rows.Close()
	var out []Payment
	for rows.Next() {
		var p Payment
		if err := rows.Scan(&p.ID, &p.AmountCents, &p.PaidOn, &p.Method, &p.Note); err != nil {
			return nil, fmt.Errorf("list payments: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// Get returns one invoice with its lines and payments.
func Get(ctx context.Context, db *sql.DB, id uuid.UUID) (Invoice, error) {
	org, err := orgctx.From(ctx)
	if err != nil {
		return Invoice{}, err
	}
	v, err := scanInvoice(db.QueryRowContext(ctx, selectInvoice+` WHERE i.id = $1 AND i.org_id = $2`, id, org))
	if errors.Is(err, sql.ErrNoRows) {
		return Invoice{}, apperr.ErrNotFound
	}
	if err != nil {
		return Invoice{}, fmt.Errorf("get invoice: %w", err)
	}
	if v.Lines, err = loadLines(ctx, db, id); err != nil {
		return Invoice{}, err
	}
	if v.Payments, err = loadPayments(ctx, db, id); err != nil {
		return Invoice{}, err
	}
	return v, nil
}

// Filter narrows a list. The zero value is every invoice, first page.
type Filter struct {
	Status   string // "", draft, sent, void, paid, partial, overdue or unpaid
	ClientID uuid.UUID
	Page     int // from 1
}

// Page is one page of invoices, newest first.
type Page struct {
	Invoices []Invoice
	// OutstandingCents is what is owed on all sent invoices of the filtered
	// client (or everyone), whatever the status filter.
	OutstandingCents int64
	Today            dates.Date
	Number           int
	HasNext          bool
}

// statusWhere mirrors Invoice.DisplayStatus; $2 is today.
var statusWhere = map[string]string{
	"":            `true`,
	StatusDraft:   `i.status = 'draft'`,
	StatusSent:    `i.status = 'sent'`,
	StatusVoid:    `i.status = 'void'`,
	StatusPaid:    `i.status = 'sent' AND p.paid >= i.total_cents`,
	StatusUnpaid:  `i.status = 'sent' AND p.paid < i.total_cents`,
	StatusOverdue: `i.status = 'sent' AND p.paid < i.total_cents AND i.due_on < $2::date`,
	StatusPartial: `i.status = 'sent' AND p.paid > 0 AND p.paid < i.total_cents AND i.due_on >= $2::date`,
}

// List returns a page of invoices without lines or payments.
func List(ctx context.Context, db *sql.DB, now time.Time, f Filter) (Page, error) {
	where, ok := statusWhere[f.Status]
	if !ok {
		return Page{}, apperr.Invalid("Unknown status filter.")
	}
	org, err := orgctx.From(ctx)
	if err != nil {
		return Page{}, err
	}
	var zone string
	if err := db.QueryRowContext(ctx, `SELECT timezone FROM business_settings WHERE org_id = $1`, org).Scan(&zone); err != nil {
		return Page{}, fmt.Errorf("get timezone: %w", err)
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return Page{}, fmt.Errorf("stored timezone: %w", err)
	}
	out := Page{Today: dates.Today(now, dates.LocationOr(ctx, loc)), Number: min(max(f.Page, 1), 1_000_000)}

	client := uuid.NullUUID{UUID: f.ClientID, Valid: f.ClientID != uuid.Nil}
	rows, err := db.QueryContext(ctx, selectInvoice+`
		WHERE i.org_id = $5 AND ($1::uuid IS NULL OR i.client_id = $1) AND $2::date IS NOT NULL AND `+where+`
		ORDER BY i.issued_on DESC, i.number DESC
		LIMIT $3 OFFSET $4`,
		client, out.Today, pageSize+1, (out.Number-1)*pageSize, org)
	if err != nil {
		return Page{}, fmt.Errorf("list invoices: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		v, err := scanInvoice(rows)
		if err != nil {
			return Page{}, fmt.Errorf("list invoices: %w", err)
		}
		out.Invoices = append(out.Invoices, v)
	}
	if err := rows.Err(); err != nil {
		return Page{}, fmt.Errorf("list invoices: %w", err)
	}
	if len(out.Invoices) > pageSize {
		out.Invoices, out.HasNext = out.Invoices[:pageSize], true
	}

	err = db.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(GREATEST(i.total_cents - COALESCE(p.paid, 0), 0)), 0)::bigint
		FROM invoices i
		LEFT JOIN (SELECT invoice_id, SUM(amount_cents) AS paid FROM payments WHERE org_id = $2 GROUP BY invoice_id) p
			ON p.invoice_id = i.id
		WHERE i.org_id = $2 AND i.status = 'sent' AND ($1::uuid IS NULL OR i.client_id = $1)`,
		client, org).Scan(&out.OutstandingCents)
	if err != nil {
		return Page{}, fmt.Errorf("sum outstanding: %w", err)
	}
	return out, nil
}
