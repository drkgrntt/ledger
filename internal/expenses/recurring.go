package expenses

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"ledger/internal/apperr"
	"ledger/internal/dates"
	"ledger/internal/orgctx"
)

// Frequencies a rule can repeat at.
const (
	Weekly  = "weekly"
	Monthly = "monthly"
	Yearly  = "yearly"
)

const (
	maxInterval = 100
	maxRules    = 1000
	// maxPerRun bounds one rule's catch-up in one run; the rest follows next run.
	maxPerRun = 520
	// minAnchorYear stops a mistyped year from back-filling decades of charges.
	minAnchorYear = 2000
)

// Rule is a charge that repeats.
type Rule struct {
	ID          uuid.UUID
	VendorID    uuid.UUID
	Vendor      string
	CategoryID  uuid.UUID
	Category    string
	ClientID    uuid.UUID
	Client      string
	AmountCents int64
	TaxCents    int64
	Note        string
	Frequency   string
	Interval    int
	Anchor      dates.Date // the first occurrence; the others are counted from it
	NextOn      dates.Date
	EndsOn      dates.Date // zero: no end
	Active      bool
}

// RuleInput is what the user enters.
type RuleInput struct {
	Vendor      string
	CategoryID  uuid.UUID
	ClientID    uuid.UUID
	AmountCents int64
	TaxCents    int64
	Note        string
	Frequency   string
	Interval    int
	Anchor      dates.Date
	EndsOn      dates.Date
}

// Occurrence is the nth date (from 0) of a series. Months and years are counted
// from anchor, so the 31st returns after a short month.
func Occurrence(anchor dates.Date, frequency string, interval, n int) dates.Date {
	if frequency == Weekly {
		return anchor.AddDays(7 * interval * n)
	}
	months := interval * n
	if frequency == Yearly {
		months *= 12
	}
	y, m, day := anchor.Time().Date()
	// Day 0 of the following month is the last day of the target month.
	last := dates.New(y, m+time.Month(months)+1, 0).Time().Day()
	return dates.New(y, m+time.Month(months), min(day, last))
}

// firstOnOrAfter is the earliest occurrence that is not before from.
func firstOnOrAfter(anchor dates.Date, frequency string, interval int, from dates.Date) dates.Date {
	for n := 0; ; n++ {
		if d := Occurrence(anchor, frequency, interval, n); !d.Before(from) {
			return d
		}
	}
}

// Joins name the org from both sides: the SQL lint counts one filter per table.
const selectRule = `
	SELECT r.id, r.vendor_id, COALESCE(v.name, ''), r.category_id, COALESCE(c.name, ''),
	       r.client_id, COALESCE(cl.name, ''), r.amount_cents, r.tax_cents, r.note,
	       r.frequency, r.interval_count, r.anchor_date, r.next_on, r.ends_on, r.active
	FROM recurring_rules r
	LEFT JOIN vendors v ON v.id = r.vendor_id AND v.org_id = r.org_id AND r.org_id = v.org_id
	LEFT JOIN categories c ON c.id = r.category_id AND c.org_id = r.org_id
	LEFT JOIN clients cl ON cl.id = r.client_id AND cl.org_id = r.org_id`

func scanRule(row interface{ Scan(...any) error }) (Rule, error) {
	var r Rule
	err := row.Scan(&r.ID, &r.VendorID, &r.Vendor, &r.CategoryID, &r.Category, &r.ClientID, &r.Client,
		&r.AmountCents, &r.TaxCents, &r.Note, &r.Frequency, &r.Interval, &r.Anchor, &r.NextOn, &r.EndsOn, &r.Active)
	return r, err
}

// GetRule returns one rule.
func GetRule(ctx context.Context, db *sql.DB, id uuid.UUID) (Rule, error) {
	org, err := orgctx.From(ctx)
	if err != nil {
		return Rule{}, err
	}
	r, err := scanRule(db.QueryRowContext(ctx, selectRule+` WHERE r.id = $1 AND r.org_id = $2`, id, org))
	if errors.Is(err, sql.ErrNoRows) {
		return Rule{}, apperr.ErrNotFound
	}
	if err != nil {
		return Rule{}, fmt.Errorf("get recurring rule: %w", err)
	}
	return r, nil
}

// Rules returns active rules first, soonest next.
func Rules(ctx context.Context, db *sql.DB) ([]Rule, error) {
	org, err := orgctx.From(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, selectRule+`
		WHERE r.org_id = $2
		ORDER BY r.active DESC, r.next_on, lower(v.name), r.id LIMIT $1`, maxRules, org)
	if err != nil {
		return nil, fmt.Errorf("list recurring rules: %w", err)
	}
	defer rows.Close()
	var out []Rule
	for rows.Next() {
		r, err := scanRule(rows)
		if err != nil {
			return nil, fmt.Errorf("list recurring rules: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func checkRule(ctx context.Context, db *sql.DB, in *RuleInput) error {
	if err := checkCharge(ctx, db, &in.Vendor, in.CategoryID, in.ClientID, in.AmountCents, in.TaxCents, &in.Note); err != nil {
		return err
	}
	switch {
	case in.Frequency != Weekly && in.Frequency != Monthly && in.Frequency != Yearly:
		return apperr.Invalid("Choose weekly, monthly or yearly.")
	case in.Interval < 1 || in.Interval > maxInterval:
		return apperr.Invalid(fmt.Sprintf("The interval must be from 1 to %d.", maxInterval))
	case !validDate(in.Anchor) || in.Anchor.Time().Year() < minAnchorYear:
		return apperr.Invalid(fmt.Sprintf("Enter a start date in %d or later.", minAnchorYear))
	case !in.EndsOn.IsZero() && !validDate(in.EndsOn):
		return apperr.Invalid("Enter a valid end date.")
	case !in.EndsOn.IsZero() && in.EndsOn.Before(in.Anchor):
		return apperr.Invalid("The end date is before the start date.")
	}
	return nil
}

// CreateRule adds an active rule whose first charge is on the anchor date, even
// if that is in the past.
func CreateRule(ctx context.Context, db *sql.DB, in RuleInput) (uuid.UUID, error) {
	var id uuid.UUID
	org, err := orgctx.From(ctx)
	if err != nil {
		return id, err
	}
	if err := checkRule(ctx, db, &in); err != nil {
		return id, err
	}
	err = inTx(ctx, db, func(tx *sql.Tx) error {
		vendorID, err := findOrCreateVendor(ctx, tx, in.Vendor)
		if err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `
			INSERT INTO recurring_rules (org_id, vendor_id, category_id, client_id, amount_cents, tax_cents, note,
			                             frequency, interval_count, anchor_date, next_on, ends_on)
			VALUES ($11, $1, $2, $3, $4, $5, $6, $7, $8, $9, $9, $10) RETURNING id`,
			vendorID, in.CategoryID, nullID(in.ClientID), in.AmountCents, in.TaxCents, in.Note,
			in.Frequency, in.Interval, in.Anchor, in.EndsOn, org).Scan(&id)
	})
	return id, err
}

// UpdateRule changes future charges only. A new schedule continues from the old
// next date, skipping dates already generated. It starts on the new start date
// instead when that is later than every charge made, or nothing was ever made,
// so a mistyped start date can be corrected.
func UpdateRule(ctx context.Context, db *sql.DB, id uuid.UUID, in RuleInput) error {
	org, err := orgctx.From(ctx)
	if err != nil {
		return err
	}
	if err := checkRule(ctx, db, &in); err != nil {
		return err
	}
	return inTx(ctx, db, func(tx *sql.Tx) error {
		var old Rule
		// The lock makes a running generation finish its charge first.
		var imported bool
		err := tx.QueryRowContext(ctx, `
			SELECT frequency, interval_count, anchor_date, next_on, source IS NOT NULL
			FROM recurring_rules WHERE id = $1 AND org_id = $2 FOR UPDATE`, id, org).
			Scan(&old.Frequency, &old.Interval, &old.Anchor, &old.NextOn, &imported)
		if errors.Is(err, sql.ErrNoRows) {
			return apperr.ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("lock recurring rule: %w", err)
		}

		next := old.NextOn
		if in.Frequency != old.Frequency || in.Interval != old.Interval || in.Anchor != old.Anchor {
			var last dates.Date
			if err := tx.QueryRowContext(ctx,
				`SELECT max(occurs_on) FROM recurring_runs WHERE rule_id = $1 AND org_id = $2`, id, org).Scan(&last); err != nil {
				return fmt.Errorf("last recurring run: %w", err)
			}
			from := old.NextOn
			// An imported rule with no runs has history elsewhere: don't backfill it.
			neverRan := last.IsZero() && !imported
			if neverRan || (in.Anchor != old.Anchor && !last.IsZero() && in.Anchor.After(last)) {
				from = in.Anchor
			}
			next = firstOnOrAfter(in.Anchor, in.Frequency, in.Interval, from)
			for {
				var ran bool
				err := tx.QueryRowContext(ctx,
					`SELECT EXISTS (SELECT 1 FROM recurring_runs WHERE rule_id = $1 AND occurs_on = $2 AND org_id = $3)`,
					id, next, org).Scan(&ran)
				if err != nil {
					return fmt.Errorf("check recurring runs: %w", err)
				}
				if !ran {
					break
				}
				next = firstOnOrAfter(in.Anchor, in.Frequency, in.Interval, next.AddDays(1))
			}
		}

		vendorID, err := findOrCreateVendor(ctx, tx, in.Vendor)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `
			UPDATE recurring_rules
			SET vendor_id = $2, category_id = $3, client_id = $4, amount_cents = $5, tax_cents = $6, note = $7,
			    frequency = $8, interval_count = $9, anchor_date = $10, next_on = $11, ends_on = $12
			WHERE id = $1 AND org_id = $13`,
			id, vendorID, in.CategoryID, nullID(in.ClientID), in.AmountCents, in.TaxCents, in.Note,
			in.Frequency, in.Interval, in.Anchor, next, in.EndsOn, org)
		return err
	})
}

// SetRuleActive pauses or resumes a rule. next_on is kept, so resuming also
// generates the dates that passed while it was paused.
func SetRuleActive(ctx context.Context, db *sql.DB, id uuid.UUID, active bool) error {
	org, err := orgctx.From(ctx)
	if err != nil {
		return err
	}
	res, err := db.ExecContext(ctx, `UPDATE recurring_rules SET active = $2 WHERE id = $1 AND org_id = $3`, id, active, org)
	if err := affected(res, err); err != nil {
		return fmt.Errorf("set recurring rule active: %w", err)
	}
	return nil
}

// DeleteRule removes a rule. The expenses it made stay.
func DeleteRule(ctx context.Context, db *sql.DB, id uuid.UUID) error {
	org, err := orgctx.From(ctx)
	if err != nil {
		return err
	}
	res, err := db.ExecContext(ctx, `DELETE FROM recurring_rules WHERE id = $1 AND org_id = $2`, id, org)
	if err := affected(res, err); err != nil {
		return fmt.Errorf("delete recurring rule: %w", err)
	}
	return nil
}

// Generate creates the expenses due on or before today and returns how many.
// It is safe to run twice or concurrently. A failing rule doesn't stop the
// others; their errors are joined.
func Generate(ctx context.Context, db *sql.DB, today dates.Date) (int, error) {
	if today.IsZero() {
		return 0, errors.New("generate recurring expenses: no date")
	}
	ids, err := dueRules(ctx, db, today)
	if err != nil {
		return 0, err
	}
	var created int
	var failures []error
	for _, id := range ids {
		for i := 0; ; i++ {
			if i == maxPerRun {
				slog.Warn("recurring rule hit the per-run limit", "rule", id, "limit", maxPerRun)
				break
			}
			made, more, err := generateOne(ctx, db, id, today)
			if err != nil {
				failures = append(failures, fmt.Errorf("recurring rule %s: %w", id, err))
				break
			}
			if made {
				created++
			}
			if !more {
				break
			}
		}
	}
	return created, errors.Join(failures...)
}

func dueRules(ctx context.Context, db *sql.DB, today dates.Date) ([]uuid.UUID, error) {
	org, err := orgctx.From(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `
		SELECT id FROM recurring_rules
		WHERE org_id = $3 AND active AND next_on <= $1 AND (ends_on IS NULL OR next_on <= ends_on)
		ORDER BY next_on, id LIMIT $2`, today, maxRules, org)
	if err != nil {
		return nil, fmt.Errorf("due recurring rules: %w", err)
	}
	defer rows.Close()
	var ids []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("due recurring rules: %w", err)
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// generateOne handles a rule's next date in one transaction. made reports a new
// expense; more that another date may be due.
func generateOne(ctx context.Context, db *sql.DB, id uuid.UUID, today dates.Date) (made, more bool, err error) {
	org, err := orgctx.From(ctx)
	if err != nil {
		return false, false, err
	}
	err = inTx(ctx, db, func(tx *sql.Tx) error {
		var r Rule
		// Re-read under a lock: it may have been paused, edited or advanced.
		err := tx.QueryRowContext(ctx, `
			SELECT frequency, interval_count, anchor_date, next_on, ends_on, active
			FROM recurring_rules WHERE id = $1 AND org_id = $2 FOR UPDATE`, id, org).
			Scan(&r.Frequency, &r.Interval, &r.Anchor, &r.NextOn, &r.EndsOn, &r.Active)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		on := firstOnOrAfter(r.Anchor, r.Frequency, r.Interval, r.NextOn)
		if !r.Active || on.After(today) || (!r.EndsOn.IsZero() && on.After(r.EndsOn)) {
			return nil
		}

		var runID uuid.UUID
		err = tx.QueryRowContext(ctx, `
			INSERT INTO recurring_runs (org_id, rule_id, occurs_on) VALUES ($3, $1, $2)
			ON CONFLICT (org_id, rule_id, occurs_on) DO NOTHING RETURNING id`, id, on, org).Scan(&runID)
		switch {
		case errors.Is(err, sql.ErrNoRows): // already generated
		case err != nil:
			return err
		default:
			_, err = tx.ExecContext(ctx, `
				WITH made AS (
					INSERT INTO expenses (org_id, spent_on, vendor_id, category_id, client_id, amount_cents,
					                      tax_cents, note, recurring_rule_id)
					SELECT org_id, $3, vendor_id, category_id, client_id, amount_cents, tax_cents, note, id
					FROM recurring_rules WHERE id = $1 AND org_id = $4
					RETURNING id
				)
				UPDATE recurring_runs SET expense_id = made.id FROM made WHERE recurring_runs.id = $2 AND recurring_runs.org_id = $4`,
				id, runID, on, org)
			if err != nil {
				return err
			}
			made = true
		}
		more = true
		_, err = tx.ExecContext(ctx, `UPDATE recurring_rules SET next_on = $2 WHERE id = $1 AND org_id = $3`,
			id, firstOnOrAfter(r.Anchor, r.Frequency, r.Interval, on.AddDays(1)), org)
		return err
	})
	if err != nil {
		return false, false, err
	}
	return made, more, nil
}
