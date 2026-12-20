package freshbooks

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"

	"ledger/internal/money"
	"ledger/internal/reports"
)

// Figure is one number computed two ways.
type Figure struct {
	Year   int // 0 for figures that are not per year
	Name   string
	Raw    int64
	Ledger int64
	Kind   FigureKind
}

// FigureKind says how to print a figure.
type FigureKind int

const (
	Dollars FigureKind = iota
	Seconds
	Count
)

// Reconciliation is the comparison of the raw files with the database.
type Reconciliation struct {
	Figures []Figure
	Skips   []Skip
}

// Differences are the figures where the two sides disagree.
func (r *Reconciliation) Differences() []Figure {
	var out []Figure
	for _, f := range r.Figures {
		if f.Raw != f.Ledger {
			out = append(out, f)
		}
	}
	return out
}

// yearFigures is what the raw side adds up for one year.
type yearFigures struct {
	invoiced, collected, other, expense, seconds, billable int64
	categories                                             map[string]int64
	invoices, payments, expenses, times, incomes           int64
}

func (r *Raw) year(by map[int]*yearFigures, date string) (*yearFigures, bool) {
	if len(date) < 4 {
		return nil, false
	}
	y, err := strconv.Atoi(date[:4])
	if err != nil {
		return nil, false
	}
	f := by[y]
	if f == nil {
		f = &yearFigures{categories: map[string]int64{}}
		by[y] = f
	}
	return f, true
}

// rawFigures adds up the raw records without going through the importer's
// mapping, so a mapping mistake shows up as a difference. Records that Run skips
// are left out of the sums and returned as skips.
func rawFigures(raw *Raw) (by map[int]*yearFigures, clients int64, skips []Skip, err error) {
	by = map[int]*yearFigures{}
	bad := func(what, id string) error { return fmt.Errorf("%s %s: cannot read its date or amount", what, id) }

	cs, err := decode[clientRec](FileClients, raw.Clients)
	if err != nil {
		return nil, 0, nil, err
	}
	clients = int64(len(cs))
	cats, err := decode[categoryRec](FileCategories, raw.Categories)
	if err != nil {
		return nil, 0, nil, err
	}
	catName := map[string]string{}
	for _, c := range cats {
		catName[first(c.ID, c.CategoryID)] = c.Name
	}

	invs, err := decode[invoiceRec](FileInvoices, raw.Invoices)
	if err != nil {
		return nil, 0, nil, err
	}
	for _, v := range invs {
		id := first(v.ID, v.InvoiceID)
		f, ok := raw.year(by, v.CreateDate)
		cents, cerr := v.Amount.cents()
		if !ok || cerr != nil {
			return nil, 0, nil, bad("invoice", id)
		}
		f.invoices++
		st := strings.ToLower(strings.TrimSpace(v.V3Status))
		if v.VisState == 0 && st != "draft" && !voidStatuses[st] {
			f.invoiced += cents
		}
	}

	pays, err := decode[paymentRec](FilePayments, raw.Payments)
	if err != nil {
		return nil, 0, nil, err
	}
	for _, p := range pays {
		id := first(p.ID, p.PaymentID)
		if p.VisState != 0 {
			skips = append(skips, Skip{ResPayments, id, "deleted or archived in FreshBooks"})
			continue
		}
		f, ok := raw.year(by, p.Date)
		cents, cerr := p.Amount.cents()
		if !ok || cerr != nil {
			return nil, 0, nil, bad("payment", id)
		}
		f.payments++
		f.collected += cents
	}

	exps, err := decode[expenseRec](FileExpenses, raw.Expenses)
	if err != nil {
		return nil, 0, nil, err
	}
	for _, e := range exps {
		id := first(e.ID, e.ExpenseID)
		if e.VisState != 0 {
			skips = append(skips, Skip{ResExpenses, id, "deleted or archived in FreshBooks"})
			continue
		}
		f, ok := raw.year(by, e.Date)
		cents, cerr := e.Amount.cents()
		if !ok || cerr != nil {
			return nil, 0, nil, bad("expense", id)
		}
		f.expenses++
		f.expense += cents
		f.categories[catName[e.CategoryID.id()]] += cents
	}

	times, err := decode[timeRec](FileTimeEntries, raw.TimeEntries)
	if err != nil {
		return nil, 0, nil, err
	}
	for _, t := range times {
		id := t.ID.id()
		if t.Active || t.Internal {
			why := "internal time"
			if t.Active {
				why = "running timer"
			}
			skips = append(skips, Skip{ResTime, id, why})
			continue
		}
		f, ok := raw.year(by, t.LocalStartedAt)
		secs, serr := strconv.ParseInt(t.Duration.String(), 10, 64)
		if !ok || serr != nil {
			return nil, 0, nil, bad("time entry", id)
		}
		f.times++
		f.seconds += secs
		if t.Billable {
			f.billable += secs
		}
	}

	inc, err := decode[incomeRec](FileOtherIncome, raw.OtherIncome)
	if err != nil {
		return nil, 0, nil, err
	}
	for _, x := range inc {
		id := first(x.IncomeID, x.ID)
		if x.VisState != 0 {
			skips = append(skips, Skip{ResIncome, id, "deleted or archived in FreshBooks"})
			continue
		}
		f, ok := raw.year(by, x.Date)
		cents, cerr := x.Amount.cents()
		if !ok || cerr != nil {
			return nil, 0, nil, bad("other income", id)
		}
		f.incomes++
		f.other += cents
	}
	return by, clients, skips, nil
}

// Reconcile compares the raw files with the database, year by year.
func Reconcile(ctx context.Context, db *sql.DB, raw *Raw) (*Reconciliation, error) {
	by, rawClients, skips, err := rawFigures(raw)
	if err != nil {
		return nil, err
	}
	dbYears, err := reports.Years(ctx, db)
	if err != nil {
		return nil, err
	}
	years := map[int]bool{}
	for y := range by {
		years[y] = true
	}
	for _, y := range dbYears {
		years[y] = true
	}
	sorted := make([]int, 0, len(years))
	for y := range years {
		sorted = append(sorted, y)
	}
	sort.Ints(sorted)

	rec := &Reconciliation{Skips: skips}
	add := func(y int, name string, kind FigureKind, a, b int64) {
		rec.Figures = append(rec.Figures, Figure{Year: y, Name: name, Raw: a, Ledger: b, Kind: kind})
	}
	n, err := reports.ClientCount(ctx, db)
	if err != nil {
		return nil, err
	}
	add(0, "clients", Count, rawClients, n)

	for _, y := range sorted {
		r := by[y]
		if r == nil {
			r = &yearFigures{categories: map[string]int64{}}
		}
		fig, err := reports.Figures(ctx, db, y)
		if err != nil {
			return nil, err
		}
		pnl, err := reports.PnL(ctx, db, reports.Year(y))
		if err != nil {
			return nil, err
		}
		cnt, err := reports.CountsForYear(ctx, db, y)
		if err != nil {
			return nil, err
		}
		add(y, "invoiced", Dollars, r.invoiced, fig.InvoicedCents)
		add(y, "collected", Dollars, r.collected, fig.CollectedCents)
		add(y, "other income", Dollars, r.other, fig.OtherIncomeCents)
		add(y, "expenses", Dollars, r.expense, fig.ExpenseCents)
		names := map[string]bool{}
		for c := range r.categories {
			names[c] = true
		}
		dbCats := map[string]int64{}
		for _, c := range fig.Categories {
			names[c.Name] = true
			dbCats[c.Name] += c.AmountCents
		}
		catNames := make([]string, 0, len(names))
		for c := range names {
			catNames = append(catNames, c)
		}
		sort.Strings(catNames)
		for _, c := range catNames {
			label := c
			if label == "" {
				label = "(no category)"
			}
			add(y, "  expenses: "+label, Dollars, r.categories[c], dbCats[c])
		}
		add(y, "hours (all)", Seconds, r.seconds, fig.Seconds)
		add(y, "hours (billable)", Seconds, r.billable, fig.BillableSeconds)
		add(y, "P&L income", Dollars, r.collected+r.other, pnl.TotalIncomeCents())
		add(y, "P&L expenses", Dollars, r.expense, pnl.ExpenseCents)
		add(y, "P&L net before mileage", Dollars, r.collected+r.other-r.expense, pnl.NetCents())
		add(y, "invoices", Count, r.invoices, cnt.Invoices)
		add(y, "payments", Count, r.payments, cnt.Payments)
		add(y, "expense records", Count, r.expenses, cnt.Expenses)
		add(y, "time entries", Count, r.times, cnt.TimeEntries)
		add(y, "other income records", Count, r.incomes, cnt.OtherIncome)
	}
	return rec, nil
}

func (f Figure) format(v int64) string {
	switch f.Kind {
	case Seconds:
		neg := ""
		if v < 0 {
			neg, v = "-", -v
		}
		return fmt.Sprintf("%s%d:%02d:%02d", neg, v/3600, v%3600/60, v%60)
	case Count:
		return strconv.FormatInt(v, 10)
	}
	return money.Format(v)
}

// Write prints a table per year, then one line per difference, then the records
// that were skipped.
func (r *Reconciliation) Write(w io.Writer) {
	year := -1
	for _, f := range r.Figures {
		if f.Year != year {
			year = f.Year
			title := "All years"
			if year != 0 {
				title = strconv.Itoa(year)
			}
			fmt.Fprintf(w, "\n%s\n%-28s %16s %16s\n", title, "", "FreshBooks", "ledger")
		}
		mark := ""
		if f.Raw != f.Ledger {
			mark = "  <-- differs"
		}
		fmt.Fprintf(w, "%-28s %16s %16s%s\n", f.Name, f.format(f.Raw), f.format(f.Ledger), mark)
	}
	diffs := r.Differences()
	fmt.Fprintf(w, "\n%d differences\n", len(diffs))
	for _, f := range diffs {
		y := "all years"
		if f.Year != 0 {
			y = strconv.Itoa(f.Year)
		}
		fmt.Fprintf(w, "DIFF %s %s: FreshBooks %s, ledger %s\n", y, strings.TrimSpace(f.Name), f.format(f.Raw), f.format(f.Ledger))
	}
	if len(r.Skips) > 0 {
		fmt.Fprintf(w, "\n%d records were skipped by the import and are not in the sums above:\n", len(r.Skips))
		for _, s := range r.Skips {
			fmt.Fprintf(w, "skipped %s %s: %s\n", s.Resource, s.ID, s.Reason)
		}
	}
}
