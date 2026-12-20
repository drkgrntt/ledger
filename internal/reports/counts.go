package reports

import (
	"context"
	"database/sql"
	"fmt"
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
	r := Year(year)
	err := db.QueryRowContext(ctx, `
		SELECT (SELECT count(*) FROM invoices WHERE issued_on BETWEEN $1 AND $2),
		       (SELECT count(*) FROM payments WHERE paid_on BETWEEN $1 AND $2),
		       (SELECT count(*) FROM expenses WHERE spent_on BETWEEN $1 AND $2),
		       (SELECT count(*) FROM time_entries WHERE started_at IS NULL AND work_date BETWEEN $1 AND $2),
		       (SELECT count(*) FROM other_income WHERE received_on BETWEEN $1 AND $2)`,
		r.From, r.To).Scan(&c.Invoices, &c.Payments, &c.Expenses, &c.TimeEntries, &c.OtherIncome)
	if err != nil {
		return c, fmt.Errorf("count rows: %w", err)
	}
	return c, nil
}

// ClientCount is every client, archived or not.
func ClientCount(ctx context.Context, db *sql.DB) (int64, error) {
	var n int64
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM clients`).Scan(&n); err != nil {
		return 0, fmt.Errorf("count clients: %w", err)
	}
	return n, nil
}

// Years lists every calendar year that has an invoice, payment, expense, time
// entry or other income, oldest first.
func Years(ctx context.Context, db *sql.DB) ([]int, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT DISTINCT y::int FROM (
			SELECT extract(year FROM issued_on) AS y FROM invoices
			UNION SELECT extract(year FROM paid_on) FROM payments
			UNION SELECT extract(year FROM spent_on) FROM expenses
			UNION SELECT extract(year FROM work_date) FROM time_entries
			UNION SELECT extract(year FROM received_on) FROM other_income
		) t ORDER BY 1`)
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
