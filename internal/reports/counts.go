package reports

import (
	"context"
	"database/sql"
	"fmt"

	"ledger/internal/orgctx"
)

// Counts are row counts for one calendar year, for checking an import. Invoices
// of every status count, by issue date; running timers do not.
type Counts struct {
	Invoices    int64
	Payments    int64
	Expenses    int64
	TimeEntries int64
	OtherIncome int64
}

// CountsForYear counts the rows dated in year.
func CountsForYear(ctx context.Context, db *sql.DB, year int) (Counts, error) {
	var c Counts
	org, err := orgctx.From(ctx)
	if err != nil {
		return c, err
	}
	r := Year(year)
	err = db.QueryRowContext(ctx, `
		SELECT (SELECT count(*) FROM invoices WHERE org_id = $3 AND issued_on BETWEEN $1 AND $2),
		       (SELECT count(*) FROM payments WHERE org_id = $3 AND paid_on BETWEEN $1 AND $2),
		       (SELECT count(*) FROM expenses WHERE org_id = $3 AND spent_on BETWEEN $1 AND $2),
		       (SELECT count(*) FROM time_entries WHERE org_id = $3 AND started_at IS NULL AND work_date BETWEEN $1 AND $2),
		       (SELECT count(*) FROM other_income WHERE org_id = $3 AND received_on BETWEEN $1 AND $2)`,
		r.From, r.To, org).Scan(&c.Invoices, &c.Payments, &c.Expenses, &c.TimeEntries, &c.OtherIncome)
	if err != nil {
		return c, fmt.Errorf("count rows: %w", err)
	}
	return c, nil
}

// ClientCount is every client, archived or not.
func ClientCount(ctx context.Context, db *sql.DB) (int64, error) {
	org, err := orgctx.From(ctx)
	if err != nil {
		return 0, err
	}
	var n int64
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM clients WHERE org_id = $1`, org).Scan(&n); err != nil {
		return 0, fmt.Errorf("count clients: %w", err)
	}
	return n, nil
}

// Years lists every calendar year that has an invoice, payment, expense, time
// entry or other income, oldest first.
func Years(ctx context.Context, db *sql.DB) ([]int, error) {
	org, err := orgctx.From(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `
		SELECT DISTINCT y::int FROM (
			SELECT extract(year FROM issued_on) AS y FROM invoices WHERE org_id = $1
			UNION SELECT extract(year FROM paid_on) FROM payments WHERE org_id = $1
			UNION SELECT extract(year FROM spent_on) FROM expenses WHERE org_id = $1
			UNION SELECT extract(year FROM work_date) FROM time_entries WHERE org_id = $1
			UNION SELECT extract(year FROM received_on) FROM other_income WHERE org_id = $1
		) t ORDER BY 1`, org)
	if err != nil {
		return nil, fmt.Errorf("list years: %w", err)
	}
	defer rows.Close()
	var out []int
	for rows.Next() {
		var y int
		if err := rows.Scan(&y); err != nil {
			return nil, err
		}
		out = append(out, y)
	}
	return out, rows.Err()
}
