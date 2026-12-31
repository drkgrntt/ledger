// Package invoicing holds the invoice and payment rules. Every operation is a
// plain function so the web pages and MCP tools share them.
//
// Writes lock in one order to avoid deadlocks: the invoice row (or the settings
// row when creating), then time entries.
package invoicing

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"ledger/internal/apperr"
	"ledger/internal/dates"
	"ledger/internal/money"
	"ledger/internal/orgctx"
)

// Stored statuses.
const (
	StatusDraft = "draft"
	StatusSent  = "sent"
	StatusVoid  = "void"
)

// Computed statuses, also usable as list filters.
const (
	StatusPaid    = "paid"
	StatusPartial = "partial"
	StatusOverdue = "overdue"
	// StatusUnpaid is a filter only: sent with a balance.
	StatusUnpaid = "unpaid"
)

const (
	maxLines       = 200
	maxDescription = 2000
	maxNotes       = 2000
	maxShort       = 100
	// maxCents bounds unit prices and line amounts so that sums of maxLines
	// lines cannot overflow.
	maxCents = 10_000_000_000_000
	dueDays  = 30
)

// Invoice is one invoice. Lines and Payments are filled by Get only.
type Invoice struct {
	ID            uuid.UUID
	ClientID      uuid.UUID
	ClientName    string
	Number        string
	Status        string // draft, sent or void
	IssuedOn      dates.Date
	DueOn         dates.Date
	SubtotalCents int64
	TaxCents      int64
	TotalCents    int64
	PaidCents     int64
	Notes         string
	SentAt        *time.Time
	Source        string // set on imported invoices
	Lines         []Line
	Payments      []Payment
}

// Imported invoices are read-only apart from payments and void.
func (v Invoice) Imported() bool { return v.Source != "" }

// Editable reports whether the invoice can be changed or deleted.
func (v Invoice) Editable() bool { return v.Status == StatusDraft && !v.Imported() }

// BalanceCents is what is still owed. Nothing is owed on a void invoice.
func (v Invoice) BalanceCents() int64 {
	if v.Status == StatusVoid {
		return 0
	}
	return v.TotalCents - v.PaidCents
}

// DisplayStatus is the stored status refined by payments and the due date.
// today is the date in the business timezone.
func (v Invoice) DisplayStatus(today dates.Date) string {
	switch {
	case v.Status != StatusSent:
		return v.Status
	case v.BalanceCents() <= 0:
		return StatusPaid
	case v.DueOn.Before(today):
		return StatusOverdue
	case v.PaidCents > 0:
		return StatusPartial
	}
	return StatusSent
}

// Line is one invoice line. Quantity and TaxRate are decimal strings.
type Line struct {
	ID          uuid.UUID
	Description string
	Quantity    string
	UnitCents   int64
	AmountCents int64 // before tax
	TaxName     string
	TaxRate     string // percent
}

// LineInput is a line to save. A zero ID is a new line.
type LineInput struct {
	ID          uuid.UUID
	Description string
	Quantity    string // blank means 1
	UnitCents   int64  // may be negative, for a discount
	TaxName     string
	TaxRate     string // percent, blank means 0
}

// Input is everything a person can set on a draft.
type Input struct {
	ClientID uuid.UUID
	IssuedOn dates.Date // zero means today
	DueOn    dates.Date // zero means IssuedOn + 30 days
	Notes    string
	Lines    []LineInput
}

type computed struct {
	LineInput
	amount, tax int64
}

type totals struct{ subtotal, tax, total int64 }

var (
	quantityLimit = big.NewRat(100_000_000, 1) // numeric(12,4)
	rateLimit     = big.NewRat(100, 1)
)

// parseDecimal accepts a non-negative plain decimal with at most 4 decimals,
// below or equal to max.
func parseDecimal(s string, max *big.Rat) (*big.Rat, bool) {
	// money.Percent owns the definition of a plain decimal.
	if _, err := money.Percent(0, s); err != nil || strings.HasPrefix(s, "-") {
		return nil, false
	}
	if _, frac, _ := strings.Cut(s, "."); len(strings.TrimRight(frac, "0")) > 4 {
		return nil, false
	}
	r, ok := new(big.Rat).SetString(s)
	return r, ok && r.Cmp(max) <= 0
}

func computeLines(in []LineInput) ([]computed, totals, error) {
	var t totals
	if len(in) > maxLines {
		return nil, t, apperr.Invalid("An invoice can have at most 200 lines.")
	}
	out := make([]computed, 0, len(in))
	for i, l := range in {
		bad := func(msg string) error { return apperr.Invalid(fmt.Sprintf("Line %d: %s", i+1, msg)) }
		l.Description = cleanText(l.Description)
		l.TaxName = strings.TrimSpace(l.TaxName)
		l.Quantity = strings.TrimSpace(l.Quantity)
		l.TaxRate = strings.TrimSpace(l.TaxRate)
		if l.Quantity == "" {
			l.Quantity = "1"
		}
		if l.TaxRate == "" {
			l.TaxRate = "0"
		}
		if l.Description == "" {
			return nil, t, bad("enter a description.")
		}
		if tooLong(l.Description, maxDescription) {
			return nil, t, bad("the description is too long.")
		}
		if tooLong(l.TaxName, maxShort) {
			return nil, t, bad("the tax name is too long.")
		}
		q, ok := parseDecimal(l.Quantity, quantityLimit)
		if !ok || q.Sign() == 0 || q.Cmp(quantityLimit) == 0 {
			return nil, t, bad("quantity must be above 0, with at most 4 decimals.")
		}
		if _, ok := parseDecimal(l.TaxRate, rateLimit); !ok {
			return nil, t, bad("tax percent must be from 0 to 100, with at most 4 decimals.")
		}
		if l.UnitCents > maxCents || l.UnitCents < -maxCents {
			return nil, t, bad("the unit price is too large.")
		}
		amount, err := money.Mul(l.Quantity, l.UnitCents)
		if err != nil || amount > maxCents || amount < -maxCents {
			return nil, t, bad("the amount is too large.")
		}
		tax, err := money.Percent(amount, l.TaxRate)
		if err != nil {
			return nil, t, bad("the tax is too large.")
		}
		t.subtotal += amount
		t.tax += tax
		out = append(out, computed{l, amount, tax})
	}
	t.total = t.subtotal + t.tax
	if t.total < 0 {
		return nil, t, apperr.Invalid("The invoice total cannot be negative.")
	}
	return out, t, nil
}

func tooLong(s string, n int) bool { return utf8.RuneCountInString(s) > n }

func cleanText(s string) string {
	return strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n"))
}

// prepare validates the header fields and fills the date defaults.
func prepare(in Input, today dates.Date) (Input, error) {
	if in.ClientID == uuid.Nil {
		return in, apperr.Invalid("Choose a client.")
	}
	if in.IssuedOn.IsZero() {
		in.IssuedOn = today
	}
	if in.DueOn.IsZero() {
		in.DueOn = in.IssuedOn.AddDays(dueDays)
	}
	if in.DueOn.Before(in.IssuedOn) {
		return in, apperr.Invalid("The due date cannot be before the issue date.")
	}
	in.Notes = cleanText(in.Notes)
	if tooLong(in.Notes, maxNotes) {
		return in, apperr.Invalid("Notes are limited to 2000 characters.")
	}
	return in, nil
}

func inTx(ctx context.Context, db *sql.DB, fn func(*sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

func requireClient(ctx context.Context, tx *sql.Tx, id uuid.UUID) error {
	org, err := orgctx.From(ctx)
	if err != nil {
		return err
	}
	var ok bool
	if err := tx.QueryRowContext(ctx, `SELECT true FROM clients WHERE id = $1 AND org_id = $2`, id, org).Scan(&ok); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return apperr.ErrNotFound
		}
		return fmt.Errorf("find client: %w", err)
	}
	return nil
}

// insertDraft allocates the next free number and inserts an empty draft. The
// settings row stays locked until the transaction ends.
func insertDraft(ctx context.Context, tx *sql.Tx, now time.Time, in Input) (uuid.UUID, error) {
	org, err := orgctx.From(ctx)
	if err != nil {
		return uuid.Nil, err
	}
	var next int64
	var zone string
	err = tx.QueryRowContext(ctx,
		`SELECT next_invoice_number, timezone FROM business_settings WHERE org_id = $1 FOR UPDATE`, org).Scan(&next, &zone)
	if err != nil {
		return uuid.Nil, fmt.Errorf("lock settings: %w", err)
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return uuid.Nil, fmt.Errorf("stored timezone: %w", err)
	}
	if in, err = prepare(in, dates.Today(now, dates.LocationOr(ctx, loc))); err != nil {
		return uuid.Nil, err
	}
	if err := requireClient(ctx, tx, in.ClientID); err != nil {
		return uuid.Nil, err
	}

	// Imported invoices may already hold numbers ahead of the counter.
	var number string
	for {
		number = fmt.Sprintf("%07d", next)
		var taken bool
		if err := tx.QueryRowContext(ctx,
			`SELECT EXISTS (SELECT 1 FROM invoices WHERE number = $1 AND org_id = $2)`, number, org).Scan(&taken); err != nil {
			return uuid.Nil, fmt.Errorf("check number: %w", err)
		}
		next++
		if !taken {
			break
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE business_settings SET next_invoice_number = $1 WHERE org_id = $2`, next, org); err != nil {
		return uuid.Nil, fmt.Errorf("advance number: %w", err)
	}

	var id uuid.UUID
	err = tx.QueryRowContext(ctx, `
		INSERT INTO invoices (org_id, client_id, number, issued_on, due_on, notes)
		VALUES ($6, $1, $2, $3, $4, $5) RETURNING id`,
		in.ClientID, number, in.IssuedOn, in.DueOn, in.Notes, org).Scan(&id)
	if err != nil {
		return uuid.Nil, fmt.Errorf("insert invoice: %w", err)
	}
	return id, nil
}

func insertLine(ctx context.Context, tx *sql.Tx, invoiceID uuid.UUID, position int, l computed) (uuid.UUID, error) {
	org, err := orgctx.From(ctx)
	if err != nil {
		return uuid.Nil, err
	}
	var id uuid.UUID
	err = tx.QueryRowContext(ctx, `
		INSERT INTO invoice_lines
			(org_id, invoice_id, description, quantity, unit_cents, amount_cents, tax_name, tax_rate, position)
		VALUES ($9, $1, $2, $3, $4, $5, $6, $7, $8) RETURNING id`,
		invoiceID, l.Description, l.Quantity, l.UnitCents, l.amount, l.TaxName, l.TaxRate, position, org).Scan(&id)
	if err != nil {
		return uuid.Nil, fmt.Errorf("insert line: %w", err)
	}
	return id, nil
}

func setTotals(ctx context.Context, tx *sql.Tx, id uuid.UUID, t totals) error {
	org, err := orgctx.From(ctx)
	if err != nil {
		return err
	}
	// source IS NULL is a backstop: imported totals are never recalculated.
	_, err = tx.ExecContext(ctx, `
		UPDATE invoices SET subtotal_cents = $2, tax_cents = $3, total_cents = $4
		WHERE id = $1 AND org_id = $5 AND source IS NULL`, id, t.subtotal, t.tax, t.total, org)
	if err != nil {
		return fmt.Errorf("save totals: %w", err)
	}
	return nil
}

// Create makes a draft with the next invoice number. now decides what "today"
// is, in the business timezone.
func Create(ctx context.Context, db *sql.DB, now time.Time, in Input) (uuid.UUID, error) {
	lines, t, err := computeLines(in.Lines)
	if err != nil {
		return uuid.Nil, err
	}
	var id uuid.UUID
	err = inTx(ctx, db, func(tx *sql.Tx) error {
		if id, err = insertDraft(ctx, tx, now, in); err != nil {
			return err
		}
		for i, l := range lines {
			if l.ID != uuid.Nil {
				return apperr.ErrNotFound
			}
			if _, err := insertLine(ctx, tx, id, i, l); err != nil {
				return err
			}
		}
		return setTotals(ctx, tx, id, t)
	})
	if err != nil {
		return uuid.Nil, err
	}
	return id, nil
}

type locked struct {
	status   string
	clientID uuid.UUID
	total    int64
	imported bool
}

// lockInvoice holds the invoice row for the rest of the transaction.
func lockInvoice(ctx context.Context, tx *sql.Tx, id uuid.UUID) (locked, error) {
	var v locked
	org, err := orgctx.From(ctx)
	if err != nil {
		return v, err
	}
	err = tx.QueryRowContext(ctx, `
		SELECT status, client_id, total_cents, source IS NOT NULL
		FROM invoices WHERE id = $1 AND org_id = $2 FOR UPDATE`, id, org).Scan(&v.status, &v.clientID, &v.total, &v.imported)
	if errors.Is(err, sql.ErrNoRows) {
		return v, apperr.ErrNotFound
	}
	if err != nil {
		return v, fmt.Errorf("lock invoice: %w", err)
	}
	return v, nil
}

func (v locked) requireEditable() error {
	if v.imported {
		return apperr.Invalid("Imported invoices are read-only.")
	}
	if v.status != StatusDraft {
		return apperr.Invalid("Only drafts can be changed.")
	}
	return nil
}

func lineIDs(ctx context.Context, tx *sql.Tx, invoiceID uuid.UUID) (map[uuid.UUID]bool, error) {
	org, err := orgctx.From(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT id FROM invoice_lines WHERE invoice_id = $1 AND org_id = $2`, invoiceID, org)
	if err != nil {
		return nil, fmt.Errorf("list lines: %w", err)
	}
	defer rows.Close()
	ids := map[uuid.UUID]bool{}
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("list lines: %w", err)
		}
		ids[id] = true
	}
	return ids, rows.Err()
}

// Update saves a draft. Lines with an ID are updated in place so their time
// stays linked; lines left out are deleted, which releases their time.
func Update(ctx context.Context, db *sql.DB, now time.Time, id uuid.UUID, in Input) error {
	lines, t, err := computeLines(in.Lines)
	if err != nil {
		return err
	}
	if in.IssuedOn.IsZero() || in.DueOn.IsZero() {
		return apperr.Invalid("Enter the issue and due dates.")
	}
	if in, err = prepare(in, dates.Of(now)); err != nil {
		return err
	}
	org, err := orgctx.From(ctx)
	if err != nil {
		return err
	}
	return inTx(ctx, db, func(tx *sql.Tx) error {
		v, err := lockInvoice(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := v.requireEditable(); err != nil {
			return err
		}
		if in.ClientID != v.clientID {
			if err := requireClient(ctx, tx, in.ClientID); err != nil {
				return err
			}
			var linked bool
			err := tx.QueryRowContext(ctx, `
				SELECT EXISTS (SELECT 1 FROM time_entries t
					JOIN invoice_lines l ON l.id = t.invoice_line_id AND l.org_id = t.org_id
					WHERE l.invoice_id = $1 AND t.org_id = $2)`, id, org).Scan(&linked)
			if err != nil {
				return fmt.Errorf("check linked time: %w", err)
			}
			if linked {
				return apperr.Invalid("This invoice bills time, so its client cannot change.")
			}
		}

		old, err := lineIDs(ctx, tx, id)
		if err != nil {
			return err
		}
		for i, l := range lines {
			if l.ID == uuid.Nil {
				if _, err := insertLine(ctx, tx, id, i, l); err != nil {
					return err
				}
				continue
			}
			// Also catches another invoice's line and a repeated ID.
			if !old[l.ID] {
				return apperr.ErrNotFound
			}
			delete(old, l.ID)
			_, err := tx.ExecContext(ctx, `
				UPDATE invoice_lines SET description = $2, quantity = $3, unit_cents = $4,
					amount_cents = $5, tax_name = $6, tax_rate = $7, position = $8
				WHERE id = $1 AND org_id = $9`,
				l.ID, l.Description, l.Quantity, l.UnitCents, l.amount, l.TaxName, l.TaxRate, i, org)
			if err != nil {
				return fmt.Errorf("update line: %w", err)
			}
		}
		for lineID := range old {
			if _, err := tx.ExecContext(ctx, `DELETE FROM invoice_lines WHERE id = $1 AND org_id = $2`, lineID, org); err != nil {
				return fmt.Errorf("delete line: %w", err)
			}
		}

		_, err = tx.ExecContext(ctx, `
			UPDATE invoices SET client_id = $2, issued_on = $3, due_on = $4, notes = $5 WHERE id = $1 AND org_id = $6`,
			id, in.ClientID, in.IssuedOn, in.DueOn, in.Notes, org)
		if err != nil {
			return fmt.Errorf("update invoice: %w", err)
		}
		return setTotals(ctx, tx, id, t)
	})
}

// Delete removes a draft and releases its time. The number is not reused.
func Delete(ctx context.Context, db *sql.DB, id uuid.UUID) error {
	org, err := orgctx.From(ctx)
	if err != nil {
		return err
	}
	return inTx(ctx, db, func(tx *sql.Tx) error {
		v, err := lockInvoice(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := v.requireEditable(); err != nil {
			return err
		}
		// Lines cascade, and the time entries' foreign key sets itself NULL.
		if _, err := tx.ExecContext(ctx, `DELETE FROM invoices WHERE id = $1 AND org_id = $2`, id, org); err != nil {
			return fmt.Errorf("delete invoice: %w", err)
		}
		return nil
	})
}

// MarkSent moves a draft to sent without emailing it. See Send.
func MarkSent(ctx context.Context, db *sql.DB, id uuid.UUID, now time.Time) error {
	org, err := orgctx.From(ctx)
	if err != nil {
		return err
	}
	return inTx(ctx, db, func(tx *sql.Tx) error {
		v, err := lockInvoice(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := v.requireEditable(); err != nil {
			return err
		}
		lines, err := lineIDs(ctx, tx, id)
		if err != nil {
			return err
		}
		if len(lines) == 0 {
			return apperr.Invalid("Add a line before sending.")
		}
		_, err = tx.ExecContext(ctx,
			`UPDATE invoices SET status = 'sent', sent_at = $2 WHERE id = $1 AND org_id = $3`, id, now, org)
		if err != nil {
			return fmt.Errorf("mark sent: %w", err)
		}
		return nil
	})
}

// Void cancels an invoice for good and releases its time.
func Void(ctx context.Context, db *sql.DB, id uuid.UUID) error {
	org, err := orgctx.From(ctx)
	if err != nil {
		return err
	}
	return inTx(ctx, db, func(tx *sql.Tx) error {
		v, err := lockInvoice(ctx, tx, id)
		if err != nil {
			return err
		}
		if v.status == StatusVoid {
			return apperr.Invalid("This invoice is already void.")
		}
		var paid bool
		if err := tx.QueryRowContext(ctx,
			`SELECT EXISTS (SELECT 1 FROM payments WHERE invoice_id = $1 AND org_id = $2)`, id, org).Scan(&paid); err != nil {
			return fmt.Errorf("check payments: %w", err)
		}
		if paid {
			return apperr.Invalid("Delete the payments before voiding this invoice.")
		}
		if _, err := tx.ExecContext(ctx, `UPDATE invoices SET status = 'void' WHERE id = $1 AND org_id = $2`, id, org); err != nil {
			return fmt.Errorf("void invoice: %w", err)
		}
		_, err = tx.ExecContext(ctx, `
			UPDATE time_entries SET invoice_line_id = NULL
			WHERE org_id = $2 AND invoice_line_id IN (SELECT id FROM invoice_lines WHERE invoice_id = $1 AND org_id = $2)`, id, org)
		if err != nil {
			return fmt.Errorf("release time: %w", err)
		}
		return nil
	})
}
