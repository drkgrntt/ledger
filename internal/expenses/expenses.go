// Package expenses holds the rules for expenses and their categories, vendors,
// receipts and recurring charges.
package expenses

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"ledger/internal/apperr"
	"ledger/internal/clients"
	"ledger/internal/dates"
	"ledger/internal/orgctx"
)

// PageSize is how many expenses one page of List holds.
const PageSize = 50

const (
	// maxCents keeps sums over any realistic number of rows inside int64.
	maxCents   = 1_000_000_000_000
	maxName    = 200
	maxNote    = 2000
	maxPage    = 100_000
	maxOptions = 1000
)

// Expense is money paid out. Vendor, Category and Client are display names.
// A uuid.Nil id means none, which only imported records have.
type Expense struct {
	ID              uuid.UUID
	SpentOn         dates.Date
	VendorID        uuid.UUID
	Vendor          string
	CategoryID      uuid.UUID
	Category        string
	ClientID        uuid.UUID
	Client          string
	AmountCents     int64 // total paid, tax included; negative is a refund
	TaxCents        int64
	Note            string
	RecurringRuleID uuid.UUID
	PaidBy          uuid.UUID // the member who paid; uuid.Nil is the business
	PaidByName      string
	PaidBackOn      dates.Date
}

// Input is what the user enters. ClientID uuid.Nil means no client.
type Input struct {
	SpentOn     dates.Date
	Vendor      string
	CategoryID  uuid.UUID
	ClientID    uuid.UUID
	AmountCents int64
	TaxCents    int64
	Note        string
	PaidBy      uuid.UUID
	PaidBackOn  dates.Date
}

// Filter selects expenses in an inclusive date range. Zero ids match anything.
type Filter struct {
	From, To   dates.Date
	CategoryID uuid.UUID
	VendorID   uuid.UUID
	ClientID   uuid.UUID
	Page       int // from 1
}

// Page is one page of expenses, with totals over every match.
type Page struct {
	Items      []Expense
	Count      int
	TotalCents int64
	TaxCents   int64
	Page       int
	Pages      int
}

// Joins name the org from both sides: the SQL lint counts one filter per table.
const selectExpense = `
	SELECT e.id, e.spent_on, e.vendor_id, COALESCE(v.name, ''), e.category_id, COALESCE(c.name, ''),
	       e.client_id, COALESCE(cl.name, ''), e.amount_cents, e.tax_cents, e.note, e.recurring_rule_id,
	       e.paid_by_user_id, COALESCE(split_part(u.email, '@', 1), ''), e.paid_back_on
	FROM expenses e
	LEFT JOIN vendors v ON v.id = e.vendor_id AND v.org_id = e.org_id AND e.org_id = v.org_id
	LEFT JOIN categories c ON c.id = e.category_id AND c.org_id = e.org_id
	LEFT JOIN clients cl ON cl.id = e.client_id AND cl.org_id = e.org_id
	LEFT JOIN users u ON u.id = e.paid_by_user_id`

func scanExpense(row interface{ Scan(...any) error }) (Expense, error) {
	var e Expense
	err := row.Scan(&e.ID, &e.SpentOn, &e.VendorID, &e.Vendor, &e.CategoryID, &e.Category,
		&e.ClientID, &e.Client, &e.AmountCents, &e.TaxCents, &e.Note, &e.RecurringRuleID,
		&e.PaidBy, &e.PaidByName, &e.PaidBackOn)
	return e, err
}

// Get returns one expense.
func Get(ctx context.Context, db *sql.DB, id uuid.UUID) (Expense, error) {
	org, err := orgctx.From(ctx)
	if err != nil {
		return Expense{}, err
	}
	e, err := scanExpense(db.QueryRowContext(ctx, selectExpense+` WHERE e.id = $1 AND e.org_id = $2`, id, org))
	if errors.Is(err, sql.ErrNoRows) {
		return Expense{}, apperr.ErrNotFound
	}
	if err != nil {
		return Expense{}, fmt.Errorf("get expense: %w", err)
	}
	return e, nil
}

// List returns one page of the filtered expenses, newest first.
func List(ctx context.Context, db *sql.DB, f Filter) (Page, error) {
	if !validDate(f.From) || !validDate(f.To) {
		return Page{}, apperr.Invalid("Choose a start and end date.")
	}
	if f.To.Before(f.From) {
		return Page{}, apperr.Invalid("The end date is before the start date.")
	}
	org, err := orgctx.From(ctx)
	if err != nil {
		return Page{}, err
	}
	const where = ` AND e.spent_on BETWEEN $1 AND $2
		AND ($3::uuid IS NULL OR e.category_id = $3)
		AND ($4::uuid IS NULL OR e.vendor_id = $4)
		AND ($5::uuid IS NULL OR e.client_id = $5)`
	args := []any{f.From, f.To, nullID(f.CategoryID), nullID(f.VendorID), nullID(f.ClientID), org}

	p := Page{Page: min(max(f.Page, 1), maxPage)}
	err = db.QueryRowContext(ctx, `
		SELECT count(*), COALESCE(sum(e.amount_cents), 0)::bigint, COALESCE(sum(e.tax_cents), 0)::bigint
		FROM expenses e WHERE e.org_id = $6`+where, args...).Scan(&p.Count, &p.TotalCents, &p.TaxCents)
	if err != nil {
		return Page{}, fmt.Errorf("total expenses: %w", err)
	}
	p.Pages = max(1, (p.Count+PageSize-1)/PageSize)

	rows, err := db.QueryContext(ctx, selectExpense+` WHERE e.org_id = $6`+where+`
		ORDER BY e.spent_on DESC, e.created_at DESC, e.id LIMIT $7 OFFSET $8`,
		append(args, PageSize, (p.Page-1)*PageSize)...)
	if err != nil {
		return Page{}, fmt.Errorf("list expenses: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		e, err := scanExpense(rows)
		if err != nil {
			return Page{}, fmt.Errorf("list expenses: %w", err)
		}
		p.Items = append(p.Items, e)
	}
	return p, rows.Err()
}

// Create adds an expense, creating the vendor if it is new.
func Create(ctx context.Context, db *sql.DB, in Input) (uuid.UUID, error) {
	org, err := orgctx.From(ctx)
	if err != nil {
		return uuid.Nil, err
	}
	var id uuid.UUID
	err = save(ctx, db, uuid.Nil, &in, func(tx *sql.Tx, vendorID uuid.UUID) error {
		return tx.QueryRowContext(ctx, `
			INSERT INTO expenses (org_id, spent_on, vendor_id, category_id, client_id, amount_cents, tax_cents, note,
			       paid_by_user_id, paid_back_on)
			VALUES ($8, $1, $2, $3, $4, $5, $6, $7, $9, $10) RETURNING id`,
			in.SpentOn, vendorID, in.CategoryID, nullID(in.ClientID), in.AmountCents, in.TaxCents, in.Note, org,
			nullID(in.PaidBy), in.PaidBackOn).Scan(&id)
	})
	return id, err
}

// Update replaces an expense's fields.
func Update(ctx context.Context, db *sql.DB, id uuid.UUID, in Input) error {
	org, err := orgctx.From(ctx)
	if err != nil {
		return err
	}
	return save(ctx, db, id, &in, func(tx *sql.Tx, vendorID uuid.UUID) error {
		res, err := tx.ExecContext(ctx, `
			UPDATE expenses SET spent_on = $2, vendor_id = $3, category_id = $4, client_id = $5,
			       amount_cents = $6, tax_cents = $7, note = $8,
			       paid_by_user_id = $10, paid_back_on = $11
			WHERE id = $1 AND org_id = $9`,
			id, in.SpentOn, vendorID, in.CategoryID, nullID(in.ClientID), in.AmountCents, in.TaxCents, in.Note, org,
			nullID(in.PaidBy), in.PaidBackOn)
		return affected(res, err)
	})
}

// Delete removes an expense and its receipts. A recurring charge that made it
// does not make it again.
func Delete(ctx context.Context, db *sql.DB, id uuid.UUID) error {
	org, err := orgctx.From(ctx)
	if err != nil {
		return err
	}
	res, err := db.ExecContext(ctx, `DELETE FROM expenses WHERE id = $1 AND org_id = $2`, id, org)
	if err := affected(res, err); err != nil {
		return fmt.Errorf("delete expense: %w", err)
	}
	return nil
}

// save validates in, then runs write in one transaction with the vendor id. id
// is the expense being changed, or uuid.Nil for a new one.
func save(ctx context.Context, db *sql.DB, id uuid.UUID, in *Input, write func(*sql.Tx, uuid.UUID) error) error {
	if !validDate(in.SpentOn) {
		return apperr.Invalid("Enter a date.")
	}
	if err := checkCharge(ctx, db, &in.Vendor, in.CategoryID, in.ClientID, in.AmountCents, in.TaxCents, &in.Note); err != nil {
		return err
	}
	if err := checkPayer(ctx, db, id, in.PaidBy, in.PaidBackOn); err != nil {
		return err
	}
	return inTx(ctx, db, func(tx *sql.Tx) error {
		vendorID, err := findOrCreateVendor(ctx, tx, in.Vendor)
		if err != nil {
			return err
		}
		return write(tx, vendorID)
	})
}

// checkCharge is the rules shared by expenses and recurring rules. It trims the
// vendor and note in place.
func checkCharge(ctx context.Context, db *sql.DB, vendor *string, categoryID, clientID uuid.UUID, amount, tax int64, note *string) error {
	var err error
	// Collapsing spaces keeps "Acme  Co" and "Acme Co" one vendor.
	if *vendor, err = text("Vendor", strings.Join(strings.Fields(*vendor), " "), maxName); err != nil {
		return err
	}
	if *vendor == "" {
		return apperr.Invalid("Enter a vendor.")
	}
	if *note, err = text("Note", *note, maxNote); err != nil {
		return err
	}
	switch {
	case amount == 0:
		return apperr.Invalid("The amount can't be zero.")
	case amount > maxCents || amount < -maxCents:
		return apperr.Invalid("The amount is too large.")
	case amount > 0 && (tax < 0 || tax > amount), amount < 0 && (tax > 0 || tax < amount):
		return apperr.Invalid("Tax must have the same sign as the amount and be no larger than it.")
	}
	if _, err := GetCategory(ctx, db, categoryID); errors.Is(err, apperr.ErrNotFound) {
		return apperr.Invalid("Choose a category.")
	} else if err != nil {
		return err
	}
	if clientID != uuid.Nil {
		if _, err := clients.Get(ctx, db, clientID); errors.Is(err, apperr.ErrNotFound) {
			return apperr.Invalid("Choose a client from the list.")
		} else if err != nil {
			return err
		}
	}
	return nil
}

// text trims s and rejects what Postgres can't store or what is too long.
func text(field, s string, limit int) (string, error) {
	s = strings.TrimSpace(s)
	if !utf8.ValidString(s) || strings.ContainsRune(s, 0) {
		return "", apperr.Invalid(field + " has characters that can't be saved.")
	}
	if utf8.RuneCountInString(s) > limit {
		return "", apperr.Invalid(fmt.Sprintf("%s is longer than %d characters.", field, limit))
	}
	return s, nil
}

// validDate rejects no date and years that are almost certainly typos.
func validDate(d dates.Date) bool {
	return !d.IsZero() && d.Time().Year() >= 1900 && d.Time().Year() <= 9999
}

func nullID(id uuid.UUID) any {
	if id == uuid.Nil {
		return nil
	}
	return id
}

// affected turns a write that matched no row into ErrNotFound.
func affected(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return apperr.ErrNotFound
	}
	return nil
}

func inTx(ctx context.Context, db *sql.DB, fn func(*sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}
