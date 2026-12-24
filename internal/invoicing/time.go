package invoicing

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/google/uuid"

	"ledger/internal/apperr"
	"ledger/internal/dates"
	"ledger/internal/orgctx"
)

// DraftOptions are the optional fields of a draft made from time.
type DraftOptions struct {
	Now      time.Time  // required: decides "today"
	IssuedOn dates.Date // zero means today
	DueOn    dates.Date // zero means IssuedOn + 30 days
	Notes    string
}

const noTime = "There is no unbilled time for that client and date range."

// CreateFromUnbilledTime makes a draft billing the client's billable, stopped,
// unbilled entries dated from..to inclusive.
func CreateFromUnbilledTime(ctx context.Context, db *sql.DB, clientID uuid.UUID, from, to dates.Date, o DraftOptions) (uuid.UUID, error) {
	if err := checkRange(from, to); err != nil {
		return uuid.Nil, err
	}
	var id uuid.UUID
	err := inTx(ctx, db, func(tx *sql.Tx) error {
		var err error
		id, err = insertDraft(ctx, tx, o.Now, Input{ClientID: clientID, IssuedOn: o.IssuedOn, DueOn: o.DueOn, Notes: o.Notes})
		if err != nil {
			return err
		}
		return billTime(ctx, tx, id, clientID, from, to)
	})
	if err != nil {
		return uuid.Nil, err
	}
	return id, nil
}

// AddUnbilledTime appends lines for unbilled time to a draft.
func AddUnbilledTime(ctx context.Context, db *sql.DB, invoiceID uuid.UUID, from, to dates.Date) error {
	return inTx(ctx, db, func(tx *sql.Tx) error {
		v, err := lockInvoice(ctx, tx, invoiceID)
		if err != nil {
			return err
		}
		if err := v.requireEditable(); err != nil {
			return err
		}
		if err := checkRange(from, to); err != nil {
			return err
		}
		return billTime(ctx, tx, invoiceID, v.clientID, from, to)
	})
}

func checkRange(from, to dates.Date) error {
	if from.IsZero() || to.IsZero() {
		return apperr.Invalid("Enter both dates of the time range.")
	}
	if to.Before(from) {
		return apperr.Invalid("The range must not end before it starts.")
	}
	return nil
}

type timeGroup struct {
	project uuid.NullUUID
	name    string
	rate    int64
	seconds int64
	entries []uuid.UUID
}

// unbilled locks the matching entries and groups them by project and rate. A
// concurrent call waits on the lock, then no longer sees entries we linked.
func unbilled(ctx context.Context, tx *sql.Tx, clientID uuid.UUID, from, to dates.Date) ([]*timeGroup, error) {
	org, err := orgctx.From(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT t.id, t.project_id, COALESCE(p.name, ''),
			COALESCE(p.rate_cents, c.default_rate_cents), t.duration_seconds
		FROM time_entries t
		JOIN clients c ON c.id = t.client_id AND c.org_id = t.org_id
		LEFT JOIN projects p ON p.id = t.project_id AND p.org_id = t.org_id
		WHERE t.org_id = $4 AND t.client_id = $1 AND t.billable AND t.started_at IS NULL
			AND t.invoice_line_id IS NULL AND t.duration_seconds > 0
			AND t.work_date BETWEEN $2 AND $3
		ORDER BY lower(p.name) NULLS FIRST, t.project_id, t.work_date, t.id
		FOR UPDATE OF t`, clientID, from, to, org)
	if err != nil {
		return nil, fmt.Errorf("find unbilled time: %w", err)
	}
	defer rows.Close()

	type key struct {
		project uuid.NullUUID
		rate    int64
	}
	byKey := map[key]*timeGroup{}
	var out []*timeGroup
	for rows.Next() {
		var entry uuid.UUID
		var g timeGroup
		var seconds int64
		if err := rows.Scan(&entry, &g.project, &g.name, &g.rate, &seconds); err != nil {
			return nil, fmt.Errorf("find unbilled time: %w", err)
		}
		k := key{g.project, g.rate}
		if byKey[k] == nil {
			byKey[k] = &g
			out = append(out, &g)
		}
		byKey[k].seconds += seconds
		byKey[k].entries = append(byKey[k].entries, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("find unbilled time: %w", err)
	}
	return out, nil
}

// billTime adds one line per group, links the entries and recomputes totals.
func billTime(ctx context.Context, tx *sql.Tx, invoiceID, clientID uuid.UUID, from, to dates.Date) error {
	groups, err := unbilled(ctx, tx, clientID, from, to)
	if err != nil {
		return err
	}

	existing, err := loadLines(ctx, tx, invoiceID)
	if err != nil {
		return err
	}
	all := make([]LineInput, 0, len(existing)+len(groups))
	for _, l := range existing {
		all = append(all, LineInput{ID: l.ID, Description: l.Description, Quantity: l.Quantity,
			UnitCents: l.UnitCents, TaxName: l.TaxName, TaxRate: l.TaxRate})
	}

	var billed []*timeGroup
	for _, g := range groups {
		hundredths := (g.seconds*100 + 1800) / 3600 // hours, half up
		// Too little to bill: left unbilled for a later invoice.
		if hundredths == 0 {
			continue
		}
		name := g.name
		if name == "" {
			name = "Time"
		}
		all = append(all, LineInput{
			Description: fmt.Sprintf("%s (%s to %s)", name, from, to),
			Quantity:    fmt.Sprintf("%d.%02d", hundredths/100, hundredths%100),
			UnitCents:   g.rate,
		})
		billed = append(billed, g)
	}
	if len(billed) == 0 {
		return apperr.Invalid(noTime)
	}
	lines, t, err := computeLines(all)
	if err != nil {
		return err
	}

	org, err := orgctx.From(ctx)
	if err != nil {
		return err
	}
	var position int
	if err := tx.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(position) + 1, 0) FROM invoice_lines WHERE invoice_id = $1 AND org_id = $2`,
		invoiceID, org).Scan(&position); err != nil {
		return fmt.Errorf("next position: %w", err)
	}
	for i, l := range lines[len(existing):] {
		lineID, err := insertLine(ctx, tx, invoiceID, position+i, l)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx,
			`UPDATE time_entries SET invoice_line_id = $1 WHERE id = ANY($2::uuid[]) AND org_id = $3`,
			lineID, idStrings(billed[i].entries), org)
		if err != nil {
			return fmt.Errorf("link time: %w", err)
		}
	}
	return setTotals(ctx, tx, invoiceID, t)
}

func idStrings(ids []uuid.UUID) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = id.String()
	}
	return out
}
