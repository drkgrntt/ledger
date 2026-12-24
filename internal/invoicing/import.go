package invoicing

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"ledger/internal/apperr"
	"ledger/internal/dates"
	"ledger/internal/importer"
	"ledger/internal/orgctx"
)

// ImportLine is one line of an invoice from another system. Amounts are kept as
// given, not recalculated from quantity and price.
type ImportLine struct {
	Description string
	Quantity    string // plain decimal, at most 4 places, never negative
	UnitCents   int64
	AmountCents int64
	TaxName     string
	TaxRate     string // percent
}

// ImportInput is an invoice from another system. Totals are stored exactly as
// given (docs/DECISIONS.md: imported totals are never recalculated).
type ImportInput struct {
	ClientExternalID string
	Number           string
	Status           string // draft, sent or void
	IssuedOn         dates.Date
	DueOn            dates.Date
	SubtotalCents    int64
	TaxCents         int64
	TotalCents       int64
	Notes            string
	SentAt           *time.Time
	Lines            []ImportLine
}

var quantityRe = regexp.MustCompile(`^(\d{1,8})(\.\d{1,4})?$`)
var rateRe = regexp.MustCompile(`^(\d{1,3})(\.\d{1,4})?$`)

// check refuses data that cannot be a real invoice. The totals are not
// recalculated, but they must agree with each other.
func (in ImportInput) check() (ImportInput, error) {
	in.Number = strings.TrimSpace(in.Number)
	in.Notes = strings.TrimSpace(in.Notes)
	switch {
	case in.Number == "" || utf8.RuneCountInString(in.Number) > maxShort:
		return in, apperr.Invalid("An imported invoice needs a number.")
	case in.Status != StatusDraft && in.Status != StatusSent && in.Status != StatusVoid:
		return in, apperr.Invalid("An imported invoice has an unknown status.")
	case in.IssuedOn.IsZero() || in.DueOn.IsZero():
		return in, apperr.Invalid("An imported invoice needs issue and due dates.")
	case len(in.Lines) > maxLines:
		return in, apperr.Invalid("An imported invoice has too many lines.")
	case utf8.RuneCountInString(in.Notes) > 20*maxNotes:
		return in, apperr.Invalid("An imported invoice note is too long.")
	}
	var sum int64
	for i, l := range in.Lines {
		if l.Quantity == "" {
			in.Lines[i].Quantity = "1"
		} else if !quantityRe.MatchString(l.Quantity) {
			return in, apperr.Invalid("An imported invoice line has an invalid quantity.")
		}
		if l.TaxRate == "" {
			in.Lines[i].TaxRate = "0"
		} else if !rateRe.MatchString(l.TaxRate) {
			return in, apperr.Invalid("An imported invoice line has an invalid tax rate.")
		}
		if abs(l.UnitCents) > maxCents || abs(l.AmountCents) > maxCents {
			return in, apperr.Invalid("An imported invoice line amount is out of range.")
		}
		in.Lines[i].Description = strings.TrimSpace(l.Description)
		if utf8.RuneCountInString(in.Lines[i].Description) > 20*maxDescription {
			return in, apperr.Invalid("An imported invoice line description is too long.")
		}
		sum += l.AmountCents
	}
	if abs(in.TotalCents) > maxCents || abs(in.SubtotalCents) > maxCents || abs(in.TaxCents) > maxCents {
		return in, apperr.Invalid("An imported invoice total is out of range.")
	}
	if sum != in.SubtotalCents || in.SubtotalCents+in.TaxCents != in.TotalCents {
		return in, apperr.Invalid("An imported invoice's lines, tax and total do not add up.")
	}
	return in, nil
}

func abs(n int64) int64 {
	if n < 0 {
		return -n
	}
	return n
}

// ImportInvoice creates or updates an invoice and its lines. Lines are matched
// by position, so an invoice line keeps its id (and the time entries on it)
// when the import runs again.
func ImportInvoice(ctx context.Context, db importer.DBTX, in ImportInput, source, externalID string, raw []byte) (uuid.UUID, importer.Outcome, error) {
	in, err := in.check()
	if err != nil {
		return uuid.Nil, 0, err
	}
	if source == "" || externalID == "" {
		return uuid.Nil, 0, apperr.Invalid("An imported invoice needs a source and an id.")
	}
	org, err := orgctx.From(ctx)
	if err != nil {
		return uuid.Nil, 0, err
	}
	var clientID uuid.UUID
	err = db.QueryRowContext(ctx, `SELECT id FROM clients WHERE org_id = $3 AND source = $1 AND external_id = $2`,
		source, in.ClientExternalID, org).Scan(&clientID)
	if errors.Is(err, sql.ErrNoRows) {
		return uuid.Nil, 0, fmt.Errorf("invoice %s: its client %q was not imported", externalID, in.ClientExternalID)
	}
	if err != nil {
		return uuid.Nil, 0, fmt.Errorf("find client: %w", err)
	}
	id, out, err := importer.Upsert(ctx, db, "invoices", source, externalID, `
		INSERT INTO invoices (client_id, number, status, issued_on, due_on, subtotal_cents, tax_cents, total_cents,
		                      notes, sent_at, source, external_id, source_data, org_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13::jsonb, $14)
		ON CONFLICT (org_id, source, external_id) DO UPDATE
		SET client_id = excluded.client_id, number = excluded.number, status = excluded.status,
		    issued_on = excluded.issued_on, due_on = excluded.due_on, subtotal_cents = excluded.subtotal_cents,
		    tax_cents = excluded.tax_cents, total_cents = excluded.total_cents, notes = excluded.notes,
		    sent_at = excluded.sent_at, source_data = excluded.source_data
		WHERE (invoices.client_id, invoices.number, invoices.status, invoices.issued_on, invoices.due_on,
		       invoices.subtotal_cents, invoices.tax_cents, invoices.total_cents, invoices.notes,
		       invoices.sent_at, invoices.source_data)
		      IS DISTINCT FROM (excluded.client_id, excluded.number, excluded.status, excluded.issued_on,
		       excluded.due_on, excluded.subtotal_cents, excluded.tax_cents, excluded.total_cents,
		       excluded.notes, excluded.sent_at, excluded.source_data)
		RETURNING id, (xmax = 0)`,
		clientID, in.Number, in.Status, in.IssuedOn, in.DueOn, in.SubtotalCents, in.TaxCents, in.TotalCents,
		in.Notes, in.SentAt, source, externalID, importer.JSON(raw), org)
	if err != nil {
		return uuid.Nil, 0, fmt.Errorf("import invoice: %w", err)
	}
	for pos, l := range in.Lines {
		res, err := db.ExecContext(ctx, `
			UPDATE invoice_lines
			SET description = $3, quantity = $4::numeric, unit_cents = $5, amount_cents = $6,
			    tax_name = $7, tax_rate = $8::numeric
			WHERE org_id = $9 AND invoice_id = $1 AND position = $2
			  AND (description, quantity, unit_cents, amount_cents, tax_name, tax_rate)
			      IS DISTINCT FROM ($3, $4::numeric, $5::bigint, $6::bigint, $7, $8::numeric)`,
			id, pos, l.Description, l.Quantity, l.UnitCents, l.AmountCents, l.TaxName, l.TaxRate, org)
		if err != nil {
			return uuid.Nil, 0, fmt.Errorf("import invoice line: %w", err)
		}
		if n, _ := res.RowsAffected(); n > 0 {
			out = importer.Worse(out, importer.Updated)
			continue
		}
		res, err = db.ExecContext(ctx, `
			INSERT INTO invoice_lines (org_id, invoice_id, position, description, quantity, unit_cents, amount_cents, tax_name, tax_rate)
			SELECT $9, $1, $2, $3, $4::numeric, $5, $6, $7, $8::numeric
			WHERE NOT EXISTS (SELECT 1 FROM invoice_lines WHERE invoice_id = $1 AND position = $2 AND org_id = $9)`,
			id, pos, l.Description, l.Quantity, l.UnitCents, l.AmountCents, l.TaxName, l.TaxRate, org)
		if err != nil {
			return uuid.Nil, 0, fmt.Errorf("import invoice line: %w", err)
		}
		if n, _ := res.RowsAffected(); n > 0 {
			out = importer.Worse(out, importer.Updated)
		}
	}
	res, err := db.ExecContext(ctx, `DELETE FROM invoice_lines WHERE invoice_id = $1 AND position >= $2 AND org_id = $3`, id, len(in.Lines), org)
	if err != nil {
		return uuid.Nil, 0, fmt.Errorf("remove stale invoice lines: %w", err)
	}
	if n, _ := res.RowsAffected(); n > 0 {
		out = importer.Worse(out, importer.Updated)
	}
	return id, out, nil
}

// PaymentImport is a payment from another system.
type PaymentImport struct {
	InvoiceExternalID string
	AmountCents       int64
	PaidOn            dates.Date
	Method            string
	Note              string
}

// ImportPayment creates or updates a payment on an imported invoice.
func ImportPayment(ctx context.Context, db importer.DBTX, in PaymentImport, source, externalID string, raw []byte) (uuid.UUID, importer.Outcome, error) {
	in.Method, in.Note = strings.TrimSpace(in.Method), strings.TrimSpace(in.Note)
	switch {
	case in.AmountCents == 0 || abs(in.AmountCents) > maxCents:
		return uuid.Nil, 0, apperr.Invalid("An imported payment needs an amount.")
	case in.PaidOn.IsZero() || in.PaidOn.Time().Year() < 1900 || in.PaidOn.Time().Year() > 2100:
		return uuid.Nil, 0, apperr.Invalid("An imported payment needs a valid date.")
	case source == "" || externalID == "":
		return uuid.Nil, 0, apperr.Invalid("An imported payment needs a source and an id.")
	}
	org, err := orgctx.From(ctx)
	if err != nil {
		return uuid.Nil, 0, err
	}
	var invoiceID uuid.UUID
	err = db.QueryRowContext(ctx, `SELECT id FROM invoices WHERE org_id = $3 AND source = $1 AND external_id = $2`,
		source, in.InvoiceExternalID, org).Scan(&invoiceID)
	if errors.Is(err, sql.ErrNoRows) {
		return uuid.Nil, 0, fmt.Errorf("payment %s: its invoice %q was not imported", externalID, in.InvoiceExternalID)
	}
	if err != nil {
		return uuid.Nil, 0, fmt.Errorf("find invoice: %w", err)
	}
	id, out, err := importer.Upsert(ctx, db, "payments", source, externalID, `
		INSERT INTO payments (invoice_id, amount_cents, paid_on, method, note, source, external_id, source_data, org_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8::jsonb, $9)
		ON CONFLICT (org_id, source, external_id) DO UPDATE
		SET invoice_id = excluded.invoice_id, amount_cents = excluded.amount_cents, paid_on = excluded.paid_on,
		    method = excluded.method, note = excluded.note, source_data = excluded.source_data
		WHERE (payments.invoice_id, payments.amount_cents, payments.paid_on, payments.method, payments.note,
		       payments.source_data)
		      IS DISTINCT FROM (excluded.invoice_id, excluded.amount_cents, excluded.paid_on, excluded.method,
		       excluded.note, excluded.source_data)
		RETURNING id, (xmax = 0)`,
		invoiceID, in.AmountCents, in.PaidOn, in.Method, in.Note, source, externalID, importer.JSON(raw), org)
	if err != nil {
		return uuid.Nil, 0, fmt.Errorf("import payment: %w", err)
	}
	return id, out, nil
}

// RaiseNextNumber lifts the next invoice number to at least next. It never
// lowers it, so a number already handed out is not reused. It reports whether
// the counter moved.
func RaiseNextNumber(ctx context.Context, db importer.DBTX, next int64) (bool, error) {
	if next < 1 {
		return false, nil
	}
	org, err := orgctx.From(ctx)
	if err != nil {
		return false, err
	}
	res, err := db.ExecContext(ctx, `UPDATE business_settings SET next_invoice_number = $1 WHERE org_id = $2 AND next_invoice_number < $1`, next, org)
	if err != nil {
		return false, fmt.Errorf("raise next invoice number: %w", err)
	}
	n, err := res.RowsAffected()
	return n > 0, err
}
