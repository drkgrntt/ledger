// Package reports holds the read-only summaries and the data export. Income is
// cash basis: payments count on the day they were paid.
package reports

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"ledger/internal/apperr"
	"ledger/internal/dates"
	"ledger/internal/mileage"
	"ledger/internal/orgctx"
)

const (
	minYear, maxYear = 1900, 9999
	// maxRangeYears bounds the month by month rows.
	maxRangeYears = 50
	// maxOpenInvoices bounds the outstanding list. Its totals cover every match.
	maxOpenInvoices = 5000

	Uncategorized = "Uncategorized"
	noLine        = "No line set"
)

// Range is an inclusive span of calendar days.
type Range struct{ From, To dates.Date }

// Year is one calendar year, which is also the tax year.
func Year(year int) Range {
	return Range{dates.New(year, 1, 1), dates.New(year, 12, 31)}
}

// ValidYear reports whether year can be reported on.
func ValidYear(year int) bool { return year >= minYear && year <= maxYear }

// Check rejects missing, reversed and absurdly long ranges.
func (r Range) Check() error {
	switch {
	case r.From.IsZero() || r.To.IsZero() || !ValidYear(r.From.Time().Year()) || !ValidYear(r.To.Time().Year()):
		return apperr.Invalid("Choose a start and end date.")
	case r.To.Before(r.From):
		return apperr.Invalid("The end date is before the start date.")
	case r.To.Time().Year()-r.From.Time().Year() >= maxRangeYears:
		return apperr.Invalid("Choose a range of at most 50 years.")
	}
	return nil
}

// CategoryTotal is the expenses in one category. A uuid.Nil CategoryID is the
// expenses without one.
type CategoryTotal struct {
	CategoryID    uuid.UUID
	Name          string
	ScheduleCLine string
	AmountCents   int64
}

// LineTotal is the expenses on one Schedule C line.
type LineTotal struct {
	Line        string
	AmountCents int64
}

// ProfitAndLoss is a summary for tax prep, not tax advice.
type ProfitAndLoss struct {
	Range            Range
	IncomeCents      int64 // payments received
	OtherIncomeCents int64 // money received that is not an invoice payment
	Categories       []CategoryTotal
	Lines            []LineTotal
	ExpenseCents     int64
	Mileage          mileage.Deduction
}

// TotalIncomeCents is payments plus other income.
func (p ProfitAndLoss) TotalIncomeCents() int64 { return p.IncomeCents + p.OtherIncomeCents }

// NetCents is income less expenses.
func (p ProfitAndLoss) NetCents() int64 { return p.TotalIncomeCents() - p.ExpenseCents }

// NetAfterMileageCents also takes off the mileage deduction.
func (p ProfitAndLoss) NetAfterMileageCents() int64 { return p.NetCents() - p.Mileage.TotalCents }

// PnL is the profit and loss for r.
func PnL(ctx context.Context, db *sql.DB, r Range) (ProfitAndLoss, error) {
	p := ProfitAndLoss{Range: r}
	if err := r.Check(); err != nil {
		return p, err
	}
	var err error
	if p.IncomeCents, err = collected(ctx, db, r); err != nil {
		return p, err
	}
	if p.OtherIncomeCents, err = otherIncome(ctx, db, r); err != nil {
		return p, err
	}
	if p.Categories, err = byCategory(ctx, db, r); err != nil {
		return p, err
	}
	for _, c := range p.Categories {
		p.ExpenseCents += c.AmountCents
	}
	p.Lines = byLine(p.Categories)
	p.Mileage, err = mileage.Deduct(ctx, db, r.From, r.To)
	return p, err
}

// collected counts every payment, so an imported void invoice that still has
// one counts: the money was received.
func collected(ctx context.Context, db *sql.DB, r Range) (int64, error) {
	org, err := orgctx.From(ctx)
	if err != nil {
		return 0, err
	}
	var cents int64
	err = db.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(amount_cents), 0)::bigint FROM payments WHERE org_id = $3 AND paid_on BETWEEN $1 AND $2`,
		r.From, r.To, org).Scan(&cents)
	if err != nil {
		return 0, fmt.Errorf("sum payments: %w", err)
	}
	return cents, nil
}

func otherIncome(ctx context.Context, db *sql.DB, r Range) (int64, error) {
	org, err := orgctx.From(ctx)
	if err != nil {
		return 0, err
	}
	var cents int64
	err = db.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(amount_cents), 0)::bigint FROM other_income WHERE org_id = $3 AND received_on BETWEEN $1 AND $2`,
		r.From, r.To, org).Scan(&cents)
	if err != nil {
		return 0, fmt.Errorf("sum other income: %w", err)
	}
	return cents, nil
}

func byCategory(ctx context.Context, db *sql.DB, r Range) ([]CategoryTotal, error) {
	org, err := orgctx.From(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `
		SELECT c.id, COALESCE(c.name, ''), COALESCE(c.schedule_c_line, ''), SUM(e.amount_cents)::bigint
		FROM expenses e LEFT JOIN categories c ON c.id = e.category_id AND c.org_id = e.org_id
		WHERE e.org_id = $3 AND e.spent_on BETWEEN $1 AND $2
		GROUP BY c.id
		ORDER BY c.id IS NULL, lower(c.name), c.id`, r.From, r.To, org)
	if err != nil {
		return nil, fmt.Errorf("expenses by category: %w", err)
	}
	defer rows.Close()
	var out []CategoryTotal
	for rows.Next() {
		var c CategoryTotal
		if err := rows.Scan(&c.CategoryID, &c.Name, &c.ScheduleCLine, &c.AmountCents); err != nil {
			return nil, fmt.Errorf("expenses by category: %w", err)
		}
		if c.CategoryID == uuid.Nil {
			c.Name = Uncategorized
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// byLine groups categories by Schedule C line, in form order ("8" before "18"),
// with the unmapped ones last.
func byLine(categories []CategoryTotal) []LineTotal {
	sums := map[string]int64{}
	for _, c := range categories {
		line := strings.TrimSpace(c.ScheduleCLine)
		switch {
		case c.CategoryID == uuid.Nil:
			line = Uncategorized
		case line == "":
			line = noLine
		}
		sums[line] += c.AmountCents
	}
	out := make([]LineTotal, 0, len(sums))
	for line, cents := range sums {
		out = append(out, LineTotal{line, cents})
	}
	rank := func(s string) (int, int) {
		switch s {
		case noLine:
			return 1, 0
		case Uncategorized:
			return 2, 0
		}
		digits := s[:len(s)-len(strings.TrimLeft(s, "0123456789"))]
		n, err := strconv.Atoi(digits)
		if err != nil {
			n = 1 << 30
		}
		return 0, n
	}
	slices.SortFunc(out, func(a, b LineTotal) int {
		ag, an := rank(a.Line)
		bg, bn := rank(b.Line)
		if ag != bg {
			return ag - bg
		}
		if an != bn {
			return an - bn
		}
		return strings.Compare(a.Line, b.Line)
	})
	return out
}

// MonthTotal is one month's cash in (payments and other income) and out, limited to the days in the range.
type MonthTotal struct {
	Month        dates.Date // the first of the month
	IncomeCents  int64
	ExpenseCents int64
}

// Monthly has one row for every month touching r, empty ones included.
func Monthly(ctx context.Context, db *sql.DB, r Range) ([]MonthTotal, error) {
	if err := r.Check(); err != nil {
		return nil, err
	}
	org, err := orgctx.From(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `
		WITH months AS (
			SELECT generate_series(date_trunc('month', $1::date::timestamp), $2::date::timestamp,
			                       interval '1 month')::date AS month
		), income AS (
			SELECT month, SUM(cents) AS cents FROM (
				SELECT date_trunc('month', paid_on::timestamp)::date AS month, amount_cents AS cents
				FROM payments WHERE org_id = $3 AND paid_on BETWEEN $1 AND $2
				UNION ALL
				SELECT date_trunc('month', received_on::timestamp)::date, amount_cents
				FROM other_income WHERE org_id = $3 AND received_on BETWEEN $1 AND $2
			) received GROUP BY month
		), spent AS (
			SELECT date_trunc('month', spent_on::timestamp)::date AS month, SUM(amount_cents) AS cents
			FROM expenses WHERE org_id = $3 AND spent_on BETWEEN $1 AND $2 GROUP BY 1
		)
		SELECT m.month, COALESCE(i.cents, 0)::bigint, COALESCE(s.cents, 0)::bigint
		FROM months m
		LEFT JOIN income i USING (month)
		LEFT JOIN spent s USING (month)
		ORDER BY m.month`, r.From, r.To, org)
	if err != nil {
		return nil, fmt.Errorf("monthly totals: %w", err)
	}
	defer rows.Close()
	var out []MonthTotal
	for rows.Next() {
		var m MonthTotal
		if err := rows.Scan(&m.Month, &m.IncomeCents, &m.ExpenseCents); err != nil {
			return nil, fmt.Errorf("monthly totals: %w", err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// SumMonths adds up monthly rows.
func SumMonths(months []MonthTotal) (income, expense int64) {
	for _, m := range months {
		income += m.IncomeCents
		expense += m.ExpenseCents
	}
	return income, expense
}

// OpenInvoice is a sent invoice with money still owed.
type OpenInvoice struct {
	ID           uuid.UUID
	Number       string
	Client       string
	IssuedOn     dates.Date
	DueOn        dates.Date
	TotalCents   int64
	PaidCents    int64
	BalanceCents int64
	Overdue      bool
}

// Outstanding is what is owed today. Totals cover every open invoice, even if
// Invoices was cut short.
type Outstanding struct {
	Invoices         []OpenInvoice // oldest due first
	Count            int
	OutstandingCents int64
	OverdueCount     int
	OverdueCents     int64
}

// OpenInvoices lists sent invoices with a balance. Overdue means due before today.
func OpenInvoices(ctx context.Context, db *sql.DB, today dates.Date) (Outstanding, error) {
	var out Outstanding
	org, err := orgctx.From(ctx)
	if err != nil {
		return out, err
	}
	rows, err := db.QueryContext(ctx, `
		SELECT i.id, i.number, c.name, i.issued_on, i.due_on, i.total_cents, p.paid,
		       i.total_cents - p.paid, i.due_on < $1::date,
		       count(*) OVER (), (SUM(i.total_cents - p.paid) OVER ())::bigint,
		       count(*) FILTER (WHERE i.due_on < $1::date) OVER (),
		       COALESCE(SUM(i.total_cents - p.paid) FILTER (WHERE i.due_on < $1::date) OVER (), 0)::bigint
		FROM invoices i
		JOIN clients c ON c.id = i.client_id AND c.org_id = i.org_id
		CROSS JOIN LATERAL (
			SELECT COALESCE(SUM(amount_cents), 0)::bigint AS paid FROM payments WHERE invoice_id = i.id AND org_id = i.org_id
		) p
		WHERE i.org_id = $3 AND i.status = 'sent' AND p.paid < i.total_cents
		ORDER BY i.due_on, i.number
		LIMIT $2`, today, maxOpenInvoices, org)
	if err != nil {
		return out, fmt.Errorf("outstanding invoices: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var v OpenInvoice
		if err := rows.Scan(&v.ID, &v.Number, &v.Client, &v.IssuedOn, &v.DueOn, &v.TotalCents, &v.PaidCents,
			&v.BalanceCents, &v.Overdue, &out.Count, &out.OutstandingCents, &out.OverdueCount, &out.OverdueCents); err != nil {
			return out, fmt.Errorf("outstanding invoices: %w", err)
		}
		out.Invoices = append(out.Invoices, v)
	}
	return out, rows.Err()
}

// ClientHours is one client's stopped time.
type ClientHours struct {
	ClientID        uuid.UUID
	Client          string
	Seconds         int64
	BillableSeconds int64
}

// Hours is time by client. A running timer counts only once stopped.
type Hours struct {
	Clients         []ClientHours // most time first
	Seconds         int64
	BillableSeconds int64
}

// HoursByClient sums the time worked in r.
func HoursByClient(ctx context.Context, db *sql.DB, r Range) (Hours, error) {
	var out Hours
	if err := r.Check(); err != nil {
		return out, err
	}
	org, err := orgctx.From(ctx)
	if err != nil {
		return out, err
	}
	rows, err := db.QueryContext(ctx, `
		SELECT c.id, c.name, SUM(t.duration_seconds),
		       COALESCE(SUM(t.duration_seconds) FILTER (WHERE t.billable), 0)
		FROM time_entries t JOIN clients c ON c.id = t.client_id AND c.org_id = t.org_id
		WHERE t.org_id = $3 AND t.started_at IS NULL AND t.work_date BETWEEN $1 AND $2
		GROUP BY c.id
		ORDER BY 3 DESC, lower(c.name), c.id`, r.From, r.To, org)
	if err != nil {
		return out, fmt.Errorf("hours by client: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var h ClientHours
		if err := rows.Scan(&h.ClientID, &h.Client, &h.Seconds, &h.BillableSeconds); err != nil {
			return out, fmt.Errorf("hours by client: %w", err)
		}
		out.Clients = append(out.Clients, h)
		out.Seconds += h.Seconds
		out.BillableSeconds += h.BillableSeconds
	}
	return out, rows.Err()
}

// Unbilled is billable, stopped time not yet on an invoice, of any date. The
// amount is rounded per entry, as on the time page.
type Unbilled struct {
	Seconds     int64
	AmountCents int64
}

// UnbilledTime sums it.
func UnbilledTime(ctx context.Context, db *sql.DB) (Unbilled, error) {
	var u Unbilled
	org, err := orgctx.From(ctx)
	if err != nil {
		return u, err
	}
	err = db.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(t.duration_seconds), 0),
		       COALESCE(SUM(ROUND(t.duration_seconds::numeric * COALESCE(p.rate_cents, c.default_rate_cents) / 3600)), 0)::bigint
		FROM time_entries t
		JOIN clients c ON c.id = t.client_id AND c.org_id = t.org_id
		LEFT JOIN projects p ON p.id = t.project_id AND p.org_id = t.org_id
		WHERE t.org_id = $1 AND t.billable AND t.started_at IS NULL AND t.invoice_line_id IS NULL`, org).
		Scan(&u.Seconds, &u.AmountCents)
	if err != nil {
		return u, fmt.Errorf("unbilled time: %w", err)
	}
	return u, nil
}

// YearFigures are the per-year numbers to reconcile against FreshBooks.
type YearFigures struct {
	Year             int
	InvoicedCents    int64 // sent invoices by issue date, tax included; no drafts or voids
	CollectedCents   int64 // payments by paid date
	OtherIncomeCents int64 // other income by received date
	Categories       []CategoryTotal
	ExpenseCents     int64
	Seconds          int64
	BillableSeconds  int64
	Miles            string
}

// Figures gathers one calendar year's numbers.
func Figures(ctx context.Context, db *sql.DB, year int) (YearFigures, error) {
	f := YearFigures{Year: year}
	if !ValidYear(year) {
		return f, apperr.Invalid("Enter a year, such as 2026.")
	}
	r := Year(year)
	org, err := orgctx.From(ctx)
	if err != nil {
		return f, err
	}
	err = db.QueryRowContext(ctx, `
		SELECT (SELECT COALESCE(SUM(total_cents), 0)::bigint FROM invoices
		        WHERE org_id = $3 AND status = 'sent' AND issued_on BETWEEN $1 AND $2),
		       (SELECT COALESCE(SUM(miles), 0)::numeric(20, 2)::text FROM trips WHERE org_id = $3 AND driven_on BETWEEN $1 AND $2)`,
		r.From, r.To, org).Scan(&f.InvoicedCents, &f.Miles)
	if err != nil {
		return f, fmt.Errorf("year figures: %w", err)
	}
	if f.CollectedCents, err = collected(ctx, db, r); err != nil {
		return f, err
	}
	if f.OtherIncomeCents, err = otherIncome(ctx, db, r); err != nil {
		return f, err
	}
	if f.Categories, err = byCategory(ctx, db, r); err != nil {
		return f, err
	}
	for _, c := range f.Categories {
		f.ExpenseCents += c.AmountCents
	}
	hours, err := HoursByClient(ctx, db, r)
	f.Seconds, f.BillableSeconds = hours.Seconds, hours.BillableSeconds
	return f, err
}
