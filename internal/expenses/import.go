package expenses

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

// refTables are the only tables resolve may read: the name goes into SQL.
var refTables = map[string]bool{"categories": true, "vendors": true, "clients": true, "recurring_rules": true}

// resolve finds an imported row by its external id. An empty external id means
// "none" and gives uuid.Nil; one that is not found is an error, so a record can
// never silently lose its category or client.
func resolve(ctx context.Context, db importer.DBTX, table, source, externalID string) (uuid.UUID, error) {
	if externalID == "" {
		return uuid.Nil, nil
	}
	if !refTables[table] {
		return uuid.Nil, fmt.Errorf("resolve: unknown table %q", table)
	}
	org, err := orgctx.From(ctx)
	if err != nil {
		return uuid.Nil, err
	}
	var id uuid.UUID
	err = db.QueryRowContext(ctx, `SELECT id FROM `+table+` WHERE org_id = $3 AND source = $1 AND external_id = $2`,
		source, externalID, org).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return uuid.Nil, fmt.Errorf("%s %q was not imported (needed by a record that refers to it)", table, externalID)
	}
	if err != nil {
		return uuid.Nil, fmt.Errorf("find %s: %w", table, err)
	}
	return id, nil
}

// ImportCategory creates or updates a category from another system.
func ImportCategory(ctx context.Context, db importer.DBTX, name, source, externalID string, raw []byte) (uuid.UUID, importer.Outcome, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > maxName {
		return uuid.Nil, 0, apperr.Invalid("An imported category needs a name of 1 to 200 characters.")
	}
	if source == "" || externalID == "" {
		return uuid.Nil, 0, apperr.Invalid("An imported category needs a source and an id.")
	}
	org, err := orgctx.From(ctx)
	if err != nil {
		return uuid.Nil, 0, err
	}
	id, out, err := importer.Upsert(ctx, db, "categories", source, externalID, `
		INSERT INTO categories (name, source, external_id, source_data, org_id)
		VALUES ($1, $2, $3, $4::jsonb, $5)
		ON CONFLICT (org_id, source, external_id) DO UPDATE
		SET name = excluded.name, source_data = excluded.source_data
		WHERE (categories.name, categories.source_data) IS DISTINCT FROM (excluded.name, excluded.source_data)
		RETURNING id, (xmax = 0)`, name, source, externalID, importer.JSON(raw), org)
	if err != nil {
		return uuid.Nil, 0, fmt.Errorf("import category: %w", err)
	}
	return id, out, nil
}

// ImportVendor creates or updates a vendor from another system.
func ImportVendor(ctx context.Context, db importer.DBTX, name, source, externalID string, raw []byte) (uuid.UUID, importer.Outcome, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > maxName {
		return uuid.Nil, 0, apperr.Invalid("An imported vendor needs a name of 1 to 200 characters.")
	}
	if source == "" || externalID == "" {
		return uuid.Nil, 0, apperr.Invalid("An imported vendor needs a source and an id.")
	}
	org, err := orgctx.From(ctx)
	if err != nil {
		return uuid.Nil, 0, err
	}
	id, out, err := importer.Upsert(ctx, db, "vendors", source, externalID, `
		INSERT INTO vendors (name, source, external_id, source_data, org_id)
		VALUES ($1, $2, $3, $4::jsonb, $5)
		ON CONFLICT (org_id, source, external_id) DO UPDATE
		SET name = excluded.name, source_data = excluded.source_data
		WHERE (vendors.name, vendors.source_data) IS DISTINCT FROM (excluded.name, excluded.source_data)
		RETURNING id, (xmax = 0)`, name, source, externalID, importer.JSON(raw), org)
	if err != nil {
		return uuid.Nil, 0, fmt.Errorf("import vendor: %w", err)
	}
	return id, out, nil
}

// ImportInput is an expense from another system. The *ExternalID fields name
// rows imported earlier from the same source; empty means none.
type ImportInput struct {
	SpentOn            dates.Date
	VendorExternalID   string
	CategoryExternalID string
	ClientExternalID   string
	AmountCents        int64
	TaxCents           int64
	Note               string
}

// ImportExpense creates or updates an expense. It never touches
// recurring_rule_id: ImportRule links expenses to their rule.
func ImportExpense(ctx context.Context, db importer.DBTX, in ImportInput, source, externalID string, raw []byte) (uuid.UUID, importer.Outcome, error) {
	in.Note = strings.TrimSpace(in.Note)
	switch {
	case !validDate(in.SpentOn) || in.SpentOn.Time().Year() > 2100:
		return uuid.Nil, 0, apperr.Invalid("An imported expense needs a valid date.")
	case in.AmountCents > maxCents || in.AmountCents < -maxCents || in.TaxCents < 0 || in.TaxCents > maxCents:
		return uuid.Nil, 0, apperr.Invalid("An imported expense amount is out of range.")
	case len(in.Note) > 20*maxNote:
		return uuid.Nil, 0, apperr.Invalid("An imported expense note is too long.")
	case source == "" || externalID == "":
		return uuid.Nil, 0, apperr.Invalid("An imported expense needs a source and an id.")
	}
	vendor, err := resolve(ctx, db, "vendors", source, in.VendorExternalID)
	if err != nil {
		return uuid.Nil, 0, err
	}
	category, err := resolve(ctx, db, "categories", source, in.CategoryExternalID)
	if err != nil {
		return uuid.Nil, 0, err
	}
	client, err := resolve(ctx, db, "clients", source, in.ClientExternalID)
	if err != nil {
		return uuid.Nil, 0, err
	}
	org, err := orgctx.From(ctx)
	if err != nil {
		return uuid.Nil, 0, err
	}
	id, out, err := importer.Upsert(ctx, db, "expenses", source, externalID, `
		INSERT INTO expenses (spent_on, vendor_id, category_id, client_id, amount_cents, tax_cents, note,
		                      source, external_id, source_data, org_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10::jsonb, $11)
		ON CONFLICT (org_id, source, external_id) DO UPDATE
		SET spent_on = excluded.spent_on, vendor_id = excluded.vendor_id, category_id = excluded.category_id,
		    client_id = excluded.client_id, amount_cents = excluded.amount_cents, tax_cents = excluded.tax_cents,
		    note = excluded.note, source_data = excluded.source_data
		WHERE (expenses.spent_on, expenses.vendor_id, expenses.category_id, expenses.client_id,
		       expenses.amount_cents, expenses.tax_cents, expenses.note, expenses.source_data)
		      IS DISTINCT FROM (excluded.spent_on, excluded.vendor_id, excluded.category_id, excluded.client_id,
		       excluded.amount_cents, excluded.tax_cents, excluded.note, excluded.source_data)
		RETURNING id, (xmax = 0)`,
		in.SpentOn, nullID(vendor), nullID(category), nullID(client), in.AmountCents, in.TaxCents, in.Note,
		source, externalID, importer.JSON(raw), org)
	if err != nil {
		return uuid.Nil, 0, fmt.Errorf("import expense: %w", err)
	}
	return id, out, nil
}

// ImportRuleInput is a recurring profile from another system. It always arrives
// inactive; NextOn is computed from LastOccurrence, the date of the newest
// imported expense it made (zero if none), so switching it on later does not
// repeat a charge that is already in the books.
type ImportRuleInput struct {
	VendorExternalID   string
	CategoryExternalID string
	ClientExternalID   string
	AmountCents        int64
	TaxCents           int64
	Note               string
	Frequency          string
	Interval           int
	Anchor             dates.Date
	EndsOn             dates.Date
	LastOccurrence     dates.Date
	// ExpenseExternalIDs are imported expenses this profile made. They get
	// recurring_rule_id set. No recurring_runs rows are written.
	ExpenseExternalIDs []string
}

// ImportRule creates or updates an inactive recurring rule. An existing rule's
// active flag is never changed, so an import after the rule was switched on
// cannot switch it off.
func ImportRule(ctx context.Context, db importer.DBTX, in ImportRuleInput, source, externalID string, raw []byte) (uuid.UUID, importer.Outcome, error) {
	in.Note = strings.TrimSpace(in.Note)
	switch {
	case in.Frequency != "weekly" && in.Frequency != "monthly" && in.Frequency != "yearly":
		return uuid.Nil, 0, apperr.Invalid("An imported recurring rule has an unknown frequency.")
	case in.Interval < 1 || in.Interval > 1000:
		return uuid.Nil, 0, apperr.Invalid("An imported recurring rule has an invalid interval.")
	case !validDate(in.Anchor):
		return uuid.Nil, 0, apperr.Invalid("An imported recurring rule needs a start date.")
	case !in.EndsOn.IsZero() && in.EndsOn.Before(in.Anchor):
		return uuid.Nil, 0, apperr.Invalid("An imported recurring rule ends before it starts.")
	case in.AmountCents > maxCents || in.AmountCents < -maxCents || in.TaxCents < 0:
		return uuid.Nil, 0, apperr.Invalid("An imported recurring rule amount is out of range.")
	case source == "" || externalID == "":
		return uuid.Nil, 0, apperr.Invalid("An imported recurring rule needs a source and an id.")
	}
	next := in.Anchor
	if !in.LastOccurrence.IsZero() {
		next = firstOnOrAfter(in.Anchor, in.Frequency, in.Interval, in.LastOccurrence.AddDays(1))
	}
	vendor, err := resolve(ctx, db, "vendors", source, in.VendorExternalID)
	if err != nil {
		return uuid.Nil, 0, err
	}
	category, err := resolve(ctx, db, "categories", source, in.CategoryExternalID)
	if err != nil {
		return uuid.Nil, 0, err
	}
	client, err := resolve(ctx, db, "clients", source, in.ClientExternalID)
	if err != nil {
		return uuid.Nil, 0, err
	}
	org, err := orgctx.From(ctx)
	if err != nil {
		return uuid.Nil, 0, err
	}
	id, out, err := importer.Upsert(ctx, db, "recurring_rules", source, externalID, `
		INSERT INTO recurring_rules (vendor_id, category_id, client_id, amount_cents, tax_cents, note, frequency,
		                             interval_count, anchor_date, next_on, ends_on, active, source, external_id, source_data, org_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, false, $12, $13, $14::jsonb, $15)
		ON CONFLICT (org_id, source, external_id) DO UPDATE
		SET vendor_id = excluded.vendor_id, category_id = excluded.category_id, client_id = excluded.client_id,
		    amount_cents = excluded.amount_cents, tax_cents = excluded.tax_cents, note = excluded.note,
		    frequency = excluded.frequency, interval_count = excluded.interval_count,
		    anchor_date = excluded.anchor_date, next_on = excluded.next_on, ends_on = excluded.ends_on,
		    source_data = excluded.source_data
		WHERE (recurring_rules.vendor_id, recurring_rules.category_id, recurring_rules.client_id,
		       recurring_rules.amount_cents, recurring_rules.tax_cents, recurring_rules.note,
		       recurring_rules.frequency, recurring_rules.interval_count, recurring_rules.anchor_date,
		       recurring_rules.next_on, recurring_rules.ends_on, recurring_rules.source_data)
		      IS DISTINCT FROM (excluded.vendor_id, excluded.category_id, excluded.client_id,
		       excluded.amount_cents, excluded.tax_cents, excluded.note, excluded.frequency,
		       excluded.interval_count, excluded.anchor_date, excluded.next_on, excluded.ends_on,
		       excluded.source_data)
		RETURNING id, (xmax = 0)`,
		nullID(vendor), nullID(category), nullID(client), in.AmountCents, in.TaxCents, in.Note, in.Frequency,
		in.Interval, in.Anchor, next, in.EndsOn, source, externalID, importer.JSON(raw), org)
	if err != nil {
		return uuid.Nil, 0, fmt.Errorf("import recurring rule: %w", err)
	}
	if len(in.ExpenseExternalIDs) > 0 {
		res, err := db.ExecContext(ctx, `
			UPDATE expenses SET recurring_rule_id = $1
			WHERE org_id = $4 AND source = $2 AND external_id = ANY($3) AND recurring_rule_id IS DISTINCT FROM $1`,
			id, source, in.ExpenseExternalIDs, org)
		if err != nil {
			return uuid.Nil, 0, fmt.Errorf("link expenses to recurring rule: %w", err)
		}
		if n, _ := res.RowsAffected(); n > 0 {
			out = importer.Worse(out, importer.Updated)
		}
	}
	return id, out, nil
}
