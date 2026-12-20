package freshbooks

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"ledger/internal/clients"
	"ledger/internal/dates"
	"ledger/internal/expenses"
	"ledger/internal/importer"
	"ledger/internal/invoicing"
	"ledger/internal/money"
	"ledger/internal/otherincome"
	"ledger/internal/settings"
	"ledger/internal/timetracking"
)

// ErrCutover means the app is live: imports would overwrite edits made here.
var ErrCutover = errors.New("cutover is marked in the business settings: imports are closed")

// Resource names, in import order, as printed.
const (
	ResClients  = "clients"
	ResProjects = "projects"
	ResCats     = "categories"
	ResVendors  = "vendors"
	ResInvoices = "invoices"
	ResPayments = "payments"
	ResExpenses = "expenses"
	ResProfiles = "recurring profiles"
	ResTime     = "time entries"
	ResIncome   = "other income"
)

// Tally counts what one resource did.
type Tally struct {
	Name                                 string
	Created, Updated, Unchanged, Skipped int
}

// Skip is a record left out on purpose. Only ids and reasons are kept: the
// records are real financial data.
type Skip struct{ Resource, ID, Reason string }

// Report is what Run did, or in a dry run would have done.
type Report struct {
	Applied  bool
	Tallies  []Tally
	Skips    []Skip
	Notes    []string
	tallyIdx map[string]int
}

func (r *Report) tally(name string) *Tally {
	if r.tallyIdx == nil {
		r.tallyIdx = map[string]int{}
	}
	i, ok := r.tallyIdx[name]
	if !ok {
		r.Tallies = append(r.Tallies, Tally{Name: name})
		i = len(r.Tallies) - 1
		r.tallyIdx[name] = i
	}
	return &r.Tallies[i]
}

func (r *Report) count(name string, o importer.Outcome) {
	t := r.tally(name)
	switch o {
	case importer.Created:
		t.Created++
	case importer.Updated:
		t.Updated++
	default:
		t.Unchanged++
	}
}

func (r *Report) skip(resource, id, reason string) {
	r.tally(resource).Skipped++
	r.Skips = append(r.Skips, Skip{resource, id, reason})
}

// Write prints the report. It never prints record contents.
func (r *Report) Write(w io.Writer) {
	mode := "DRY RUN (rolled back, nothing was written)"
	if r.Applied {
		mode = "APPLIED (committed)"
	}
	fmt.Fprintf(w, "%s\n", mode)
	fmt.Fprintf(w, "%-20s %8s %8s %10s %8s\n", "", "created", "updated", "unchanged", "skipped")
	for _, t := range r.Tallies {
		fmt.Fprintf(w, "%-20s %8d %8d %10d %8d\n", t.Name, t.Created, t.Updated, t.Unchanged, t.Skipped)
	}
	for _, s := range r.Skips {
		fmt.Fprintf(w, "skipped %s %s: %s\n", s.Resource, s.ID, s.Reason)
	}
	for _, n := range r.Notes {
		fmt.Fprintln(w, n)
	}
}

// Run maps the raw records into the database inside one transaction. Without
// apply the transaction is rolled back at the end, so constraint violations
// still show. Any error rolls everything back. It never calls the API.
func Run(ctx context.Context, db *sql.DB, raw *Raw, apply bool) (*Report, error) {
	store := settings.New(db)
	cfg, err := store.Get(ctx)
	if err != nil {
		return nil, err
	}
	if cfg.CutoverAt != nil {
		return nil, ErrCutover
	}
	loc, err := time.LoadLocation(cfg.Timezone)
	if err != nil {
		return nil, fmt.Errorf("business timezone: %w", err)
	}
	m, err := newMapper(raw, loc)
	if err != nil {
		return nil, err
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit

	rep := &Report{}
	if err := m.run(ctx, tx, rep); err != nil {
		return nil, err
	}
	if apply {
		if err := tx.Commit(); err != nil {
			return nil, fmt.Errorf("commit: %w", err)
		}
		rep.Applied = true
	}
	return rep, nil
}

type mapper struct {
	raw *Raw
	loc *time.Location

	clients  []clientRec
	projects []projectRec
	cats     []categoryRec
	invoices []invoiceRec
	payments []paymentRec
	expenses []expenseRec
	profiles []profileRec
	times    []timeRec
	income   []incomeRec
}

func newMapper(raw *Raw, loc *time.Location) (*mapper, error) {
	m := &mapper{raw: raw, loc: loc}
	var err error
	for _, step := range []func() error{
		func() (e error) { m.clients, e = decode[clientRec](FileClients, raw.Clients); return },
		func() (e error) { m.projects, e = decode[projectRec](FileProjects, raw.Projects); return },
		func() (e error) { m.cats, e = decode[categoryRec](FileCategories, raw.Categories); return },
		func() (e error) { m.invoices, e = decode[invoiceRec](FileInvoices, raw.Invoices); return },
		func() (e error) { m.payments, e = decode[paymentRec](FilePayments, raw.Payments); return },
		func() (e error) { m.expenses, e = decode[expenseRec](FileExpenses, raw.Expenses); return },
		func() (e error) { m.profiles, e = decode[profileRec](FileExpenseProfiles, raw.ExpenseProfiles); return },
		func() (e error) { m.times, e = decode[timeRec](FileTimeEntries, raw.TimeEntries); return },
		func() (e error) { m.income, e = decode[incomeRec](FileOtherIncome, raw.OtherIncome); return },
	} {
		if err = step(); err != nil {
			return nil, err
		}
	}
	return m, nil
}

// fail wraps an error with the record it came from: resource and id only.
func fail(resource, id string, err error) error {
	return fmt.Errorf("%s %s: %w", resource, id, err)
}

func (m *mapper) run(ctx context.Context, db importer.DBTX, rep *Report) error {
	const src = importer.FreshBooks

	// 1. clients
	for i, c := range m.clients {
		id := c.ID.id()
		if id == "" {
			return fail("client", "#"+strconv.Itoa(i+1), errors.New("has no id"))
		}
		name, contact := strings.TrimSpace(c.Organization), ""
		person := strings.TrimSpace(c.First + " " + c.Last)
		if name == "" {
			name = person
		} else {
			contact = person
		}
		in := clients.ImportInput{
			Input:    clients.Input{Name: name, Contact: contact, Email: c.Email, Address: address(c)},
			Archived: c.VisState != 0,
		}
		_, o, err := clients.Import(ctx, db, in, src, id, m.raw.Clients[i])
		if err != nil {
			return fail("client", id, err)
		}
		rep.count(ResClients, o)
	}

	// 2. projects
	for i, p := range m.projects {
		id := p.ID.id()
		var rate *int64
		if p.Rate != "" {
			c, err := money.Parse(p.Rate.String())
			if err != nil {
				return fail("project", id, errors.New("rate is not a valid dollar amount"))
			}
			rate = &c
		}
		in := clients.ImportProjectInput{ClientExternalID: p.ClientID.id(), Name: p.Title, RateCents: rate, Archived: p.VisState != 0}
		_, o, err := clients.ImportProject(ctx, db, in, src, id, m.raw.Projects[i])
		if err != nil {
			return fail("project", id, err)
		}
		rep.count(ResProjects, o)
	}

	// 3. categories, then vendors from the name strings on expenses and profiles
	for i, c := range m.cats {
		id := first(c.ID, c.CategoryID)
		_, o, err := expenses.ImportCategory(ctx, db, c.Name, src, id, m.raw.Categories[i])
		if err != nil {
			return fail("category", id, err)
		}
		rep.count(ResCats, o)
	}
	names := map[string]bool{}
	for _, e := range m.expenses {
		if e.VisState == 0 {
			names[strings.TrimSpace(e.Vendor)] = true
		}
	}
	for _, p := range m.profiles {
		names[strings.TrimSpace(p.Vendor)] = true
	}
	delete(names, "")
	vendorNames := make([]string, 0, len(names))
	for n := range names {
		vendorNames = append(vendorNames, n)
	}
	sort.Strings(vendorNames)
	for _, n := range vendorNames {
		_, o, err := expenses.ImportVendor(ctx, db, n, src, n, nil)
		if err != nil {
			return fail("vendor", "(by name)", err)
		}
		rep.count(ResVendors, o)
	}

	// 4. invoices and lines
	links := map[string]timeLink{} // time entry id -> the line that billed it
	var maxNumber int64
	for i, v := range m.invoices {
		id := first(v.ID, v.InvoiceID)
		in, err := m.invoice(v)
		if err != nil {
			return fail("invoice", id, err)
		}
		if n, err := strconv.ParseInt(in.Number, 10, 64); err == nil && n > maxNumber {
			maxNumber = n
		}
		if in.Status != invoicing.StatusVoid { // voiding releases the time
			for pos, l := range v.Lines {
				for _, te := range l.TimeEntries {
					if te.id() == "" {
						continue
					}
					if prev, dup := links[te.id()]; dup && prev.invoice != id {
						return fail("invoice", id, fmt.Errorf("time entry %s is billed on two invoices", te))
					}
					links[te.id()] = timeLink{id, pos}
				}
			}
		}
		_, o, err := invoicing.ImportInvoice(ctx, db, in, src, id, m.raw.Invoices[i])
		if err != nil {
			return fail("invoice", id, err)
		}
		rep.count(ResInvoices, o)
	}
	if maxNumber > 0 {
		raised, err := invoicing.RaiseNextNumber(ctx, db, maxNumber+1)
		if err != nil {
			return err
		}
		if raised {
			rep.Notes = append(rep.Notes, fmt.Sprintf("next invoice number raised to %d", maxNumber+1))
		}
	}

	// 5. payments
	for i, p := range m.payments {
		id := first(p.ID, p.PaymentID)
		if p.VisState != 0 {
			rep.skip(ResPayments, id, "deleted or archived in FreshBooks")
			continue
		}
		cents, err := p.Amount.cents()
		if err != nil {
			return fail("payment", id, err)
		}
		date, err := dates.Parse(p.Date)
		if err != nil {
			return fail("payment", id, errors.New("date is not YYYY-MM-DD"))
		}
		in := invoicing.PaymentImport{InvoiceExternalID: p.InvoiceID.id(), AmountCents: cents, PaidOn: date, Method: p.Type, Note: p.Note}
		_, o, err := invoicing.ImportPayment(ctx, db, in, src, id, m.raw.Payments[i])
		if err != nil {
			return fail("payment", id, err)
		}
		rep.count(ResPayments, o)
	}

	// 6. expenses
	receipts := 0
	lastByProfile := map[string]dates.Date{}
	idsByProfile := map[string][]string{}
	for i, e := range m.expenses {
		id := first(e.ID, e.ExpenseID)
		if e.VisState != 0 {
			rep.skip(ResExpenses, id, "deleted or archived in FreshBooks")
			continue
		}
		if e.TaxName1 != "" || e.TaxName2 != "" {
			return fail("expense", id, errors.New("has a tax, which the importer does not handle yet"))
		}
		cents, err := e.Amount.cents()
		if err != nil {
			return fail("expense", id, err)
		}
		date, err := dates.Parse(e.Date)
		if err != nil {
			return fail("expense", id, errors.New("date is not YYYY-MM-DD"))
		}
		in := expenses.ImportInput{
			SpentOn: date, VendorExternalID: strings.TrimSpace(e.Vendor), CategoryExternalID: e.CategoryID.id(),
			ClientExternalID: e.ClientID.id(), AmountCents: cents, Note: e.Notes,
		}
		_, o, err := expenses.ImportExpense(ctx, db, in, src, id, m.raw.Expenses[i])
		if err != nil {
			return fail("expense", id, err)
		}
		rep.count(ResExpenses, o)
		if e.HasReceipt {
			receipts++
		}
		if p := e.ProfileID.id(); p != "" {
			idsByProfile[p] = append(idsByProfile[p], id)
			if date.After(lastByProfile[p]) {
				lastByProfile[p] = date
			}
		}
	}
	if receipts > 0 {
		rep.Notes = append(rep.Notes, fmt.Sprintf("%d receipts not imported", receipts))
	}

	// 7. recurring profiles: inactive, next_on after their last imported expense
	for i, p := range m.profiles {
		id := first(p.ProfileID, p.ID)
		freq, interval, err := frequency(p.Frequency)
		if err != nil {
			return fail("recurring profile", id, err)
		}
		if p.TaxName1 != "" || p.TaxName2 != "" {
			return fail("recurring profile", id, errors.New("has a tax, which the importer does not handle yet"))
		}
		cents, err := p.Amount.cents()
		if err != nil {
			return fail("recurring profile", id, err)
		}
		start, err := dates.Parse(p.StartDate)
		if err != nil {
			return fail("recurring profile", id, errors.New("start date is not YYYY-MM-DD"))
		}
		var end dates.Date
		if !p.IsInfinite && p.EndDate != "" {
			if end, err = dates.Parse(p.EndDate); err != nil {
				return fail("recurring profile", id, errors.New("end date is not YYYY-MM-DD"))
			}
		}
		var last dates.Date
		var linked []string
		for _, key := range []string{p.ProfileID.id(), p.ID.id()} {
			if key == "" {
				continue
			}
			if d := lastByProfile[key]; d.After(last) {
				last = d
			}
			linked = append(linked, idsByProfile[key]...)
		}
		in := expenses.ImportRuleInput{
			VendorExternalID: strings.TrimSpace(p.Vendor), CategoryExternalID: p.CategoryID.id(),
			ClientExternalID: p.ClientID.id(), AmountCents: cents, Note: p.Notes, Frequency: freq, Interval: interval,
			Anchor: start, EndsOn: end, LastOccurrence: last, ExpenseExternalIDs: dedupe(linked),
		}
		_, o, err := expenses.ImportRule(ctx, db, in, src, id, m.raw.ExpenseProfiles[i])
		if err != nil {
			return fail("recurring profile", id, err)
		}
		rep.count(ResProfiles, o)
	}

	// 8. time entries
	for i, t := range m.times {
		id := t.ID.id()
		if why := t.skipReason(); why != "" {
			rep.skip(ResTime, id, why)
			continue
		}
		if len(t.LocalStartedAt) < 10 {
			return fail("time entry", id, errors.New("has no local start time"))
		}
		day, err := dates.Parse(t.LocalStartedAt[:10])
		if err != nil {
			return fail("time entry", id, errors.New("local start time is not a date"))
		}
		secs, err := strconv.ParseInt(t.Duration.String(), 10, 64)
		if err != nil {
			return fail("time entry", id, errors.New("duration is not whole seconds"))
		}
		in := timetracking.ImportInput{
			ClientExternalID: t.ClientID.id(), ProjectExternalID: t.ProjectID.id(), WorkDate: day,
			DurationSeconds: secs, Note: t.Note, Billable: t.Billable,
		}
		if l, ok := links[id]; ok {
			in.InvoiceExternalID, in.LinePosition = l.invoice, l.position
		}
		_, o, err := timetracking.Import(ctx, db, in, src, id, m.raw.TimeEntries[i])
		if err != nil {
			return fail("time entry", id, err)
		}
		rep.count(ResTime, o)
	}

	// 9. other income
	for i, x := range m.income {
		id := first(x.IncomeID, x.ID)
		if x.VisState != 0 {
			rep.skip(ResIncome, id, "deleted or archived in FreshBooks")
			continue
		}
		cents, err := x.Amount.cents()
		if err != nil {
			return fail("other income", id, err)
		}
		date, err := dates.Parse(x.Date)
		if err != nil {
			return fail("other income", id, errors.New("date is not YYYY-MM-DD"))
		}
		created, err := otherincome.Import(ctx, db, otherincome.Input{
			ReceivedOn: date, AmountCents: cents, Payer: x.Source, Category: x.CategoryName,
			Method: x.PaymentType, Note: x.Note,
		}, src, id, m.raw.OtherIncome[i])
		if err != nil {
			return fail("other income", id, err)
		}
		// otherincome.Import only inserts, so an existing row is "unchanged".
		o := importer.Unchanged
		if created {
			o = importer.Created
		}
		rep.count(ResIncome, o)
	}

	// Resources with nothing in them still print a line.
	for _, n := range []string{ResClients, ResProjects, ResCats, ResVendors, ResInvoices, ResPayments, ResExpenses, ResProfiles, ResTime, ResIncome} {
		rep.tally(n)
	}
	order := map[string]int{}
	for i, n := range []string{ResClients, ResProjects, ResCats, ResVendors, ResInvoices, ResPayments, ResExpenses, ResProfiles, ResTime, ResIncome} {
		order[n] = i
	}
	sort.SliceStable(rep.Tallies, func(a, b int) bool { return order[rep.Tallies[a].Name] < order[rep.Tallies[b].Name] })
	return nil
}

type timeLink struct {
	invoice  string
	position int
}

func dedupe(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func address(c clientRec) string {
	var parts []string
	for _, p := range []string{c.Street, c.Street2} {
		if p = strings.TrimSpace(p); p != "" {
			parts = append(parts, p)
		}
	}
	line := strings.TrimSpace(strings.Join(nonEmpty(c.City, c.Province, c.Code), " "))
	if line != "" {
		parts = append(parts, line)
	}
	if c := strings.TrimSpace(c.Country); c != "" {
		parts = append(parts, c)
	}
	return strings.Join(parts, "\n")
}

func nonEmpty(vals ...string) []string {
	var out []string
	for _, v := range vals {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

var frequencyRe = regexp.MustCompile(`^(\d+) (week|month|year)s?$`)

// shortCodeRe matches the API's own codes: "m", "y", "2w", "3m".
var shortCodeRe = regexp.MustCompile(`^(\d*)([wmy])$`)

// frequency maps FreshBooks' wording onto weekly, monthly or yearly with an
// interval. Anything else is an error, not a guess.
func frequency(s string) (string, int, error) {
	k := strings.Join(strings.Fields(strings.NewReplacer("_", " ", "-", " ").Replace(strings.ToLower(s))), " ")
	switch k {
	case "weekly", "1 week":
		return "weekly", 1, nil
	case "biweekly", "bi weekly", "fortnightly", "every two weeks":
		return "weekly", 2, nil
	case "monthly", "1 month":
		return "monthly", 1, nil
	case "quarterly":
		return "monthly", 3, nil
	case "semiannually", "semi annually", "biannually", "twice a year":
		return "monthly", 6, nil
	case "yearly", "annually", "1 year":
		return "yearly", 1, nil
	}
	if m := shortCodeRe.FindStringSubmatch(k); m != nil {
		n := 1
		if m[1] != "" {
			n, _ = strconv.Atoi(m[1])
		}
		if n >= 1 && n <= 1000 {
			return map[string]string{"w": "weekly", "m": "monthly", "y": "yearly"}[m[2]], n, nil
		}
	}
	if m := frequencyRe.FindStringSubmatch(k); m != nil {
		n, _ := strconv.Atoi(m[1])
		if n >= 1 && n <= 1000 {
			return map[string]string{"week": "weekly", "month": "monthly", "year": "yearly"}[m[2]], n, nil
		}
	}
	return "", 0, fmt.Errorf("recurrence %q is not recognised", s)
}

// known v3 statuses. Anything else stops the import.
var sentStatuses = map[string]bool{
	"sent": true, "viewed": true, "paid": true, "partial": true, "overdue": true, "outstanding": true,
	"disputed": true, "resolved": true, "autopaid": true, "auto-paid": true,
}

var voidStatuses = map[string]bool{"void": true, "voided": true, "deleted": true, "cancelled": true, "canceled": true}

// invoice maps one invoice. sent_at is the invoice date at midnight in the
// business timezone, because the API does not say when it was sent.
func (m *mapper) invoice(v invoiceRec) (invoicing.ImportInput, error) {
	var in invoicing.ImportInput
	status := strings.ToLower(strings.TrimSpace(v.V3Status))
	switch {
	case v.VisState != 0:
		in.Status = invoicing.StatusVoid
	case status == "draft":
		in.Status = invoicing.StatusDraft
	case voidStatuses[status]:
		in.Status = invoicing.StatusVoid
	case sentStatuses[status]:
		in.Status = invoicing.StatusSent
	default:
		return in, fmt.Errorf("status %q is not recognised", v.V3Status)
	}
	total, err := v.Amount.cents()
	if err != nil {
		return in, err
	}
	if d := strings.TrimSpace(v.DiscountValue.String()); d != "" && d != "0" && d != "0.00" && d != "0.0" {
		return in, errors.New("has a discount, which the importer does not handle yet")
	}
	if in.IssuedOn, err = dates.Parse(v.CreateDate); err != nil {
		return in, errors.New("create date is not YYYY-MM-DD")
	}
	if in.DueOn, err = dates.Parse(v.DueDate); err != nil {
		return in, errors.New("due date is not YYYY-MM-DD")
	}
	in.ClientExternalID, in.Number, in.Notes = v.CustomerID.id(), v.Number, v.Notes
	in.TotalCents = total
	var sub int64
	for i, l := range v.Lines {
		if strings.TrimSpace(l.TaxName2) != "" {
			return in, fmt.Errorf("line %d has a second tax, which the importer does not handle", i+1)
		}
		unit, err := l.UnitCost.cents()
		if err != nil {
			return in, fmt.Errorf("line %d: %w", i+1, err)
		}
		amt, err := l.Amount.cents()
		if err != nil {
			return in, fmt.Errorf("line %d: %w", i+1, err)
		}
		desc := strings.TrimSpace(l.Name)
		if d := strings.TrimSpace(l.Description); d != "" {
			desc = strings.TrimSpace(desc + "\n" + d)
		}
		line := invoicing.ImportLine{Description: desc, Quantity: l.Qty.String(), UnitCents: unit, AmountCents: amt}
		if n := strings.TrimSpace(l.TaxName1); n != "" {
			line.TaxName, line.TaxRate = n, l.TaxAmount1.String()
		}
		in.Lines = append(in.Lines, line)
		sub += amt
	}
	in.SubtotalCents = sub
	in.TaxCents = total - sub
	if in.TaxCents < 0 {
		return in, errors.New("lines add up to more than the total (a discount?), which the importer does not handle")
	}
	taxed := false
	for _, l := range in.Lines {
		taxed = taxed || l.TaxName != ""
	}
	if in.TaxCents > 0 && !taxed {
		return in, errors.New("total does not match its lines and no line has a tax")
	}
	if in.Status == invoicing.StatusSent {
		d := in.IssuedOn.Time()
		at := time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, m.loc)
		in.SentAt = &at
	}
	return in, nil
}
