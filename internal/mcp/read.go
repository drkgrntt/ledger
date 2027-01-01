package mcp

import (
	"context"
	"strings"

	"github.com/drkgrntt/appkit/usage"
	"github.com/google/uuid"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"ledger/internal/clients"
	"ledger/internal/dates"
	"ledger/internal/expenses"
	"ledger/internal/invoicing"
	"ledger/internal/mileage"
	"ledger/internal/timetracking"
)

type projectView struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
	Rate *amount   `json:"hourly_rate,omitempty"`
}

type clientView struct {
	ID       uuid.UUID     `json:"id"`
	Name     string        `json:"name"`
	Contact  string        `json:"contact,omitempty"`
	Email    string        `json:"email,omitempty"`
	Rate     amount        `json:"default_hourly_rate"`
	Archived bool          `json:"archived"`
	Projects []projectView `json:"projects,omitempty"`
}

type timeView struct {
	ID       uuid.UUID `json:"id"`
	ClientID uuid.UUID `json:"client_id"`
	Client   string    `json:"client"`
	Project  string    `json:"project,omitempty"`
	Date     string    `json:"date"`
	Duration string    `json:"duration"`
	Seconds  int64     `json:"seconds"`
	Note     string    `json:"note,omitempty"`
	Billable bool      `json:"billable"`
	Invoiced bool      `json:"invoiced"`
	Running  bool      `json:"timer_running"`
	Rate     amount    `json:"hourly_rate"`
	LoggedBy string    `json:"logged_by,omitempty"`
}

type invoiceView struct {
	ID       uuid.UUID     `json:"id"`
	Number   string        `json:"number"`
	ClientID uuid.UUID     `json:"client_id"`
	Client   string        `json:"client"`
	Status   string        `json:"status"`
	IssuedOn string        `json:"issued_on"`
	DueOn    string        `json:"due_on"`
	Subtotal amount        `json:"subtotal"`
	Tax      amount        `json:"tax"`
	Total    amount        `json:"total"`
	Paid     amount        `json:"paid"`
	Balance  amount        `json:"balance"`
	Notes    string        `json:"notes,omitempty"`
	Lines    []lineView    `json:"lines,omitempty"`
	Payments []paymentView `json:"payments,omitempty"`
}

type lineView struct {
	Description string `json:"description"`
	Quantity    string `json:"quantity"`
	UnitPrice   amount `json:"unit_price"`
	Amount      amount `json:"amount"`
	TaxName     string `json:"tax_name,omitempty"`
	TaxRate     string `json:"tax_percent"`
}

type paymentView struct {
	Amount amount `json:"amount"`
	PaidOn string `json:"paid_on"`
	Method string `json:"method,omitempty"`
	Note   string `json:"note,omitempty"`
}

func viewInvoice(v invoicing.Invoice, today dates.Date) invoiceView {
	out := invoiceView{
		ID: v.ID, Number: v.Number, ClientID: v.ClientID, Client: v.ClientName,
		Status: v.DisplayStatus(today), IssuedOn: v.IssuedOn.String(), DueOn: v.DueOn.String(),
		Subtotal: cash(v.SubtotalCents), Tax: cash(v.TaxCents), Total: cash(v.TotalCents),
		Paid: cash(v.PaidCents), Balance: cash(v.BalanceCents()), Notes: v.Notes,
	}
	for _, l := range v.Lines {
		out.Lines = append(out.Lines, lineView{l.Description, l.Quantity, cash(l.UnitCents), cash(l.AmountCents), l.TaxName, l.TaxRate})
	}
	for _, p := range v.Payments {
		out.Payments = append(out.Payments, paymentView{cash(p.AmountCents), p.PaidOn.String(), p.Method, p.Note})
	}
	return out
}

type expenseView struct {
	ID       uuid.UUID `json:"id"`
	Date     string    `json:"date"`
	Vendor   string    `json:"vendor"`
	Category string    `json:"category"`
	Client   string    `json:"client,omitempty"`
	Amount   amount    `json:"amount"`
	Tax      amount    `json:"tax"`
	Note     string    `json:"note,omitempty"`
	PaidBy   string    `json:"paid_by,omitempty"`
	PaidBack string    `json:"paid_back_on,omitempty"`
}

func viewExpense(e expenses.Expense) expenseView {
	v := expenseView{ID: e.ID, Date: e.SpentOn.String(), Vendor: e.Vendor, Category: e.Category, Client: e.Client,
		Amount: cash(e.AmountCents), Tax: cash(e.TaxCents), Note: e.Note, PaidBy: e.PaidByName}
	if !e.PaidBackOn.IsZero() {
		v.PaidBack = e.PaidBackOn.String()
	}
	return v
}

type tripView struct {
	ID      uuid.UUID `json:"id"`
	Date    string    `json:"date"`
	Miles   string    `json:"miles"`
	From    string    `json:"from,omitempty"`
	To      string    `json:"to,omitempty"`
	Purpose string    `json:"purpose,omitempty"`
	Client  string    `json:"client,omitempty"`
}

func viewTrip(t mileage.Trip) tripView {
	return tripView{t.ID, t.DrivenOn.String(), t.Miles, t.Origin, t.Destination, t.Purpose, t.Client}
}

type ruleView struct {
	ID        uuid.UUID `json:"id"`
	Vendor    string    `json:"vendor"`
	Category  string    `json:"category"`
	Client    string    `json:"client,omitempty"`
	Amount    amount    `json:"amount"`
	Tax       amount    `json:"tax"`
	Note      string    `json:"note,omitempty"`
	Frequency string    `json:"frequency"`
	Interval  int       `json:"interval"`
	StartsOn  string    `json:"starts_on"`
	NextOn    string    `json:"next_on"`
	EndsOn    string    `json:"ends_on,omitempty"`
	Active    bool      `json:"active"`
}

func viewRule(r expenses.Rule) ruleView {
	return ruleView{r.ID, r.Vendor, r.Category, r.Client, cash(r.AmountCents), cash(r.TaxCents), r.Note,
		r.Frequency, r.Interval, r.Anchor.String(), r.NextOn.String(), r.EndsOn.String(), r.Active}
}

type clientSearch struct {
	Query           string `json:"query,omitempty" jsonschema:"part of the name, contact or email"`
	IncludeArchived bool   `json:"include_archived,omitempty"`
	Page            int    `json:"page,omitempty" jsonschema:"from 1"`
}

type timeSearch struct {
	From     string `json:"from,omitempty" jsonschema:"first work date; default January 1 of this year"`
	To       string `json:"to,omitempty" jsonschema:"last work date; default today"`
	ClientID string `json:"client_id,omitempty"`
	Page     int    `json:"page,omitempty" jsonschema:"from 1"`
}

type invoiceSearch struct {
	Status   string `json:"status,omitempty" jsonschema:"draft, sent, void, paid, partial, overdue or unpaid; blank for all"`
	ClientID string `json:"client_id,omitempty"`
	Page     int    `json:"page,omitempty" jsonschema:"from 1"`
}

type invoiceRef struct {
	InvoiceID string `json:"invoice_id"`
}

type outstandingSearch struct {
	ClientID string `json:"client_id,omitempty"`
	Page     int    `json:"page,omitempty" jsonschema:"from 1"`
}

type expenseSearch struct {
	From     string `json:"from,omitempty" jsonschema:"first date; default January 1 of this year"`
	To       string `json:"to,omitempty" jsonschema:"last date; default today"`
	Category string `json:"category,omitempty" jsonschema:"category name or id"`
	Vendor   string `json:"vendor,omitempty" jsonschema:"exact vendor name"`
	ClientID string `json:"client_id,omitempty"`
	Page     int    `json:"page,omitempty" jsonschema:"from 1"`
}

type tripSearch struct {
	Year int `json:"year,omitempty" jsonschema:"default this year"`
	Page int `json:"page,omitempty" jsonschema:"from 1"`
}

type pageOnly struct {
	Page int `json:"page,omitempty" jsonschema:"from 1"`
}

// dateRange defaults to the year so far.
func (t tools) dateRange(ctx context.Context, fromText, toText string) (from, to dates.Date, err error) {
	today, err := t.today(ctx)
	if err != nil {
		return from, to, err
	}
	if from, err = day("from", fromText, dates.New(today.Time().Year(), 1, 1)); err != nil {
		return from, to, err
	}
	to, err = day("to", toText, today)
	return from, to, err
}

type usageInput struct {
	Days  int  `json:"days,omitempty"`
	ByDay bool `json:"by_day,omitempty"`
}

func (t tools) addReadTools(s *sdk.Server) {
	add(s, "usage_report", "How often each signed-in page (by route pattern) and tool was used over the last days (default 30, at most 365; by_day splits them by UTC day). Owners only: your org's, by member.", true,
		func(ctx context.Context, in usageInput) (any, error) { return usage.Read(ctx, in.Days, in.ByDay) })
	add(s, "search_clients", "Find clients and their active projects, with ids and rates.", true, t.searchClients)
	add(s, "search_time", "List time entries in a date range, newest first, with totals for the whole range.", true, t.searchTime)
	add(s, "search_invoices", "List invoices, newest first, without lines.", true, t.searchInvoices)
	add(s, "get_invoice", "One invoice with its lines and payments.", true, t.getInvoice)
	add(s, "outstanding", "Sent invoices still owed money, and the total owed.", true, t.outstanding)
	add(s, "search_expenses", "List expenses in a date range, newest first, with totals for the whole range.", true, t.searchExpenses)
	add(s, "search_trips", "List a year's business trips, newest first, with total miles.", true, t.searchTrips)
	add(s, "list_categories", "Expense categories.", true, t.listCategories)
	add(s, "list_recurring_rules", "Recurring expense rules, active first.", true, t.listRules)
}

func (t tools) searchClients(ctx context.Context, in clientSearch) (any, error) {
	all, err := clients.List(ctx, t.DB, in.IncludeArchived)
	if err != nil {
		return nil, err
	}
	q := strings.ToLower(strings.TrimSpace(in.Query))
	var found []clients.Client
	for _, c := range all {
		if strings.Contains(strings.ToLower(c.Name+"\n"+c.Contact+"\n"+c.Email), q) {
			found = append(found, c)
		}
	}
	found, page, more := slicePage(found, in.Page)

	projects, err := clients.PickerProjects(ctx, t.DB, uuid.Nil)
	if err != nil {
		return nil, err
	}
	byClient := map[uuid.UUID][]projectView{}
	for _, p := range projects {
		v := projectView{ID: p.ID, Name: p.Name}
		if p.RateCents != nil {
			rate := cash(*p.RateCents)
			v.Rate = &rate
		}
		byClient[p.ClientID] = append(byClient[p.ClientID], v)
	}
	out := make([]clientView, 0, len(found))
	for _, c := range found {
		out = append(out, clientView{c.ID, c.Name, c.Contact, c.Email, cash(c.DefaultRateCents), c.ArchivedAt != nil, byClient[c.ID]})
	}
	return list{out, page, more}, nil
}

func (t tools) searchTime(ctx context.Context, in timeSearch) (any, error) {
	from, to, err := t.dateRange(ctx, in.From, in.To)
	if err != nil {
		return nil, err
	}
	clientID, err := id("client_id", in.ClientID)
	if err != nil {
		return nil, err
	}
	f := timetracking.Filter{From: from, To: to, ClientID: clientID, Page: min(max(in.Page, 1), maxPage)}
	entries, more, err := timetracking.List(ctx, t.DB, f)
	if err != nil {
		return nil, err
	}
	sum, err := timetracking.Sum(ctx, t.DB, f)
	if err != nil {
		return nil, err
	}
	out := make([]timeView, 0, len(entries))
	for _, e := range entries {
		out = append(out, t.viewEntry(e))
	}
	return struct {
		list
		From            string `json:"from"`
		To              string `json:"to"`
		TotalSeconds    int64  `json:"total_seconds"`
		BillableSeconds int64  `json:"billable_seconds"`
		Unbilled        amount `json:"unbilled"`
	}{list{out, f.Page, more}, from.String(), to.String(), sum.Seconds, sum.BillableSeconds, cash(sum.UnbilledCents)}, nil
}

func (t tools) viewEntry(e timetracking.Entry) timeView {
	secs := e.Elapsed(t.Now())
	return timeView{e.ID, e.ClientID, e.ClientName, e.ProjectName, e.WorkDate.String(), timetracking.FormatDuration(secs), secs,
		e.Note, e.Billable, e.Locked(), e.Running(), cash(e.RateCents), e.LoggedBy}
}

func (t tools) invoicePage(ctx context.Context, status, client string, page int) (invoicing.Page, []invoiceView, error) {
	clientID, err := id("client_id", client)
	if err != nil {
		return invoicing.Page{}, nil, err
	}
	p, err := invoicing.List(ctx, t.DB, t.Now(), invoicing.Filter{Status: status, ClientID: clientID, Page: page})
	if err != nil {
		return p, nil, err
	}
	out := make([]invoiceView, 0, len(p.Invoices))
	for _, v := range p.Invoices {
		out = append(out, viewInvoice(v, p.Today))
	}
	return p, out, nil
}

func (t tools) searchInvoices(ctx context.Context, in invoiceSearch) (any, error) {
	p, out, err := t.invoicePage(ctx, in.Status, in.ClientID, in.Page)
	if err != nil {
		return nil, err
	}
	return list{out, p.Number, p.HasNext}, nil
}

func (t tools) outstanding(ctx context.Context, in outstandingSearch) (any, error) {
	p, out, err := t.invoicePage(ctx, invoicing.StatusUnpaid, in.ClientID, in.Page)
	if err != nil {
		return nil, err
	}
	return struct {
		list
		Total amount `json:"total_outstanding"`
	}{list{out, p.Number, p.HasNext}, cash(p.OutstandingCents)}, nil
}

func (t tools) invoice(ctx context.Context, invoiceID uuid.UUID) (any, error) {
	v, err := invoicing.Get(ctx, t.DB, invoiceID)
	if err != nil {
		return nil, err
	}
	today, err := t.today(ctx)
	if err != nil {
		return nil, err
	}
	return viewInvoice(v, today), nil
}

func (t tools) getInvoice(ctx context.Context, in invoiceRef) (any, error) {
	invoiceID, err := requiredID("invoice_id", in.InvoiceID)
	if err != nil {
		return nil, err
	}
	return t.invoice(ctx, invoiceID)
}

func (t tools) searchExpenses(ctx context.Context, in expenseSearch) (any, error) {
	from, to, err := t.dateRange(ctx, in.From, in.To)
	if err != nil {
		return nil, err
	}
	f := expenses.Filter{From: from, To: to, Page: in.Page}
	if f.ClientID, err = id("client_id", in.ClientID); err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.Category) != "" {
		if f.CategoryID, err = t.category(ctx, in.Category); err != nil {
			return nil, err
		}
	}
	var p expenses.Page
	unknownVendor := false
	if name := strings.Join(strings.Fields(in.Vendor), " "); name != "" {
		vendors, err := expenses.Vendors(ctx, t.DB)
		if err != nil {
			return nil, err
		}
		for _, v := range vendors {
			if strings.EqualFold(v.Name, name) {
				f.VendorID = v.ID
				break
			}
		}
		unknownVendor = f.VendorID == uuid.Nil
	}
	if unknownVendor {
		p = expenses.Page{Page: 1, Pages: 1}
	} else if p, err = expenses.List(ctx, t.DB, f); err != nil {
		return nil, err
	}
	out := make([]expenseView, 0, len(p.Items))
	for _, e := range p.Items {
		out = append(out, viewExpense(e))
	}
	return struct {
		list
		From  string `json:"from"`
		To    string `json:"to"`
		Count int    `json:"count"`
		Total amount `json:"total"`
		Tax   amount `json:"total_tax"`
	}{list{out, p.Page, p.Page < p.Pages}, from.String(), to.String(), p.Count, cash(p.TotalCents), cash(p.TaxCents)}, nil
}

func (t tools) searchTrips(ctx context.Context, in tripSearch) (any, error) {
	if in.Year == 0 {
		today, err := t.today(ctx)
		if err != nil {
			return nil, err
		}
		in.Year = today.Time().Year()
	}
	p, err := mileage.List(ctx, t.DB, in.Year, in.Page)
	if err != nil {
		return nil, err
	}
	out := make([]tripView, 0, len(p.Items))
	for _, trip := range p.Items {
		out = append(out, viewTrip(trip))
	}
	return struct {
		list
		Year  int    `json:"year"`
		Count int    `json:"count"`
		Miles string `json:"total_miles"`
	}{list{out, p.Page, p.Page < p.Pages}, in.Year, p.Count, p.Miles}, nil
}

func (t tools) listCategories(ctx context.Context, in pageOnly) (any, error) {
	all, err := expenses.Categories(ctx, t.DB)
	if err != nil {
		return nil, err
	}
	all, page, more := slicePage(all, in.Page)
	type view struct {
		ID   uuid.UUID `json:"id"`
		Name string    `json:"name"`
	}
	out := make([]view, 0, len(all))
	for _, c := range all {
		out = append(out, view{c.ID, c.Name})
	}
	return list{out, page, more}, nil
}

func (t tools) listRules(ctx context.Context, in pageOnly) (any, error) {
	all, err := expenses.Rules(ctx, t.DB)
	if err != nil {
		return nil, err
	}
	all, page, more := slicePage(all, in.Page)
	out := make([]ruleView, 0, len(all))
	for _, r := range all {
		out = append(out, viewRule(r))
	}
	return list{out, page, more}, nil
}
