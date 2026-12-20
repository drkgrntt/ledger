package reports

import (
	"encoding/csv"
	"io"
	"regexp"
	"strconv"
	"strings"

	"ledger/internal/money"
)

var plainNumber = regexp.MustCompile(`^[+-]?(\d+(\.\d+)?|\.\d+)$`)

// SafeCell stops a spreadsheet from running a cell as a formula. Plain numbers,
// negative ones included, are left alone.
func SafeCell(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) && !plainNumber.MatchString(s) {
		return "'" + s
	}
	return s
}

func writeRow(w *csv.Writer, cells ...string) error {
	for i := range cells {
		cells[i] = SafeCell(cells[i])
	}
	return w.Write(cells)
}

func writeAll(out io.Writer, rows [][]string) error {
	w := csv.NewWriter(out)
	for _, row := range rows {
		if err := writeRow(w, row...); err != nil {
			return err
		}
	}
	w.Flush()
	return w.Error()
}

// amount is dollars without thousands separators, so spreadsheets read a number.
func amount(cents int64) string { return strings.ReplaceAll(money.Format(cents), ",", "") }

// HoursDecimal is seconds as hours to two places, rounded half up.
func HoursDecimal(seconds int64) string {
	h := (seconds*100 + 1800) / 3600
	return strconv.FormatInt(h/100, 10) + "." + strconv.FormatInt(h%100+100, 10)[1:]
}

// WriteCSV writes the statement as section, item, Schedule C line, amount.
func (p ProfitAndLoss) WriteCSV(out io.Writer) error {
	rows := [][]string{
		{"section", "item", "schedule_c_line", "amount"},
		{"income", "Payments received", "", amount(p.IncomeCents)},
		{"income", "Other income", "", amount(p.OtherIncomeCents)},
	}
	for _, c := range p.Categories {
		rows = append(rows, []string{"expense", c.Name, c.ScheduleCLine, amount(c.AmountCents)})
	}
	for _, l := range p.Lines {
		rows = append(rows, []string{"schedule_c", "", l.Line, amount(l.AmountCents)})
	}
	rows = append(rows,
		[]string{"total", "Expenses", "", amount(p.ExpenseCents)},
		[]string{"total", "Net", "", amount(p.NetCents())},
		[]string{"total", "Mileage deduction", "", amount(p.Mileage.TotalCents)},
		[]string{"total", "Net after mileage", "", amount(p.NetAfterMileageCents())},
	)
	if p.Mileage.HasUnrated {
		rows = append(rows, []string{"warning", "Miles with no rate, not deducted: " + p.Mileage.UnratedMiles, "", ""})
	}
	rows = append(rows, []string{"note", "Summary for tax prep, not tax advice. " + p.Range.From.String() + " to " + p.Range.To.String(), "", ""})
	return writeAll(out, rows)
}

// WriteCSV writes one row per open invoice.
func (o Outstanding) WriteCSV(out io.Writer) error {
	rows := [][]string{{"number", "client", "issued_on", "due_on", "total", "paid", "balance", "overdue"}}
	for _, v := range o.Invoices {
		rows = append(rows, []string{v.Number, v.Client, v.IssuedOn.String(), v.DueOn.String(),
			amount(v.TotalCents), amount(v.PaidCents), amount(v.BalanceCents), strconv.FormatBool(v.Overdue)})
	}
	return writeAll(out, rows)
}

// WriteCSV writes one row per client.
func (h Hours) WriteCSV(out io.Writer) error {
	rows := [][]string{{"client", "hours", "billable_hours", "seconds", "billable_seconds"}}
	for _, c := range h.Clients {
		rows = append(rows, []string{c.Client, HoursDecimal(c.Seconds), HoursDecimal(c.BillableSeconds),
			strconv.FormatInt(c.Seconds, 10), strconv.FormatInt(c.BillableSeconds, 10)})
	}
	return writeAll(out, rows)
}

// WriteMonthlyCSV writes one row per month.
func WriteMonthlyCSV(out io.Writer, months []MonthTotal) error {
	rows := [][]string{{"month", "income", "expenses", "net"}}
	for _, m := range months {
		rows = append(rows, []string{m.Month.Time().Format("2006-01"), amount(m.IncomeCents),
			amount(m.ExpenseCents), amount(m.IncomeCents - m.ExpenseCents)})
	}
	return writeAll(out, rows)
}
