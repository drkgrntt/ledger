package expenses

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/google/uuid"

	"ledger/internal/apperr"
	"ledger/internal/dates"
	"ledger/internal/orgctx"
)

// Payer is a member who can be named as having paid an expense.
type Payer struct {
	ID   uuid.UUID
	Name string
}

// Owed is what the business has yet to pay one person back.
type Owed struct {
	Name  string
	Cents int64
}

// Payers lists the org's members by the part of their email before "@".
func Payers(ctx context.Context, db *sql.DB) ([]Payer, error) {
	org, err := orgctx.From(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `
		SELECT u.id, split_part(u.email, '@', 1) FROM memberships m JOIN users u ON u.id = m.user_id
		WHERE m.org_id = $1 ORDER BY lower(u.email), u.id LIMIT $2`, org, maxOptions)
	if err != nil {
		return nil, fmt.Errorf("list payers: %w", err)
	}
	defer rows.Close()
	var out []Payer
	for rows.Next() {
		var p Payer
		if err := rows.Scan(&p.ID, &p.Name); err != nil {
			return nil, fmt.Errorf("list payers: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// OwedByPerson totals what each person paid and has not been paid back, over all
// dates. Nobody with a zero total is listed.
func OwedByPerson(ctx context.Context, db *sql.DB) ([]Owed, error) {
	org, err := orgctx.From(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `
		SELECT split_part(u.email, '@', 1), sum(e.amount_cents)::bigint
		FROM expenses e JOIN users u ON u.id = e.paid_by_user_id
		WHERE e.org_id = $1 AND e.paid_back_on IS NULL
		GROUP BY u.id HAVING sum(e.amount_cents) <> 0
		ORDER BY lower(u.email), u.id LIMIT $2`, org, maxOptions)
	if err != nil {
		return nil, fmt.Errorf("total owed: %w", err)
	}
	defer rows.Close()
	var out []Owed
	for rows.Next() {
		var o Owed
		if err := rows.Scan(&o.Name, &o.Cents); err != nil {
			return nil, fmt.Errorf("total owed: %w", err)
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// checkPayer allows a current member, or whoever the expense already names, so
// that old expenses stay editable after someone leaves.
func checkPayer(ctx context.Context, db *sql.DB, expense, payer uuid.UUID, paidBack dates.Date) error {
	if payer == uuid.Nil {
		if !paidBack.IsZero() {
			return apperr.Invalid("Choose who was paid back, or clear the paid back date.")
		}
		return nil
	}
	if !paidBack.IsZero() && !validDate(paidBack) {
		return apperr.Invalid("Enter the paid back date.")
	}
	org, err := orgctx.From(ctx)
	if err != nil {
		return err
	}
	var ok bool
	err = db.QueryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM memberships WHERE user_id = $1 AND org_id = $2)
		    OR EXISTS (SELECT 1 FROM expenses WHERE id = $3 AND org_id = $2 AND paid_by_user_id = $1)`,
		payer, org, expense).Scan(&ok)
	if err != nil {
		return fmt.Errorf("check payer: %w", err)
	}
	if !ok {
		return apperr.Invalid("Choose who paid from the list.")
	}
	return nil
}
