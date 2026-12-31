package mcp

import (
	"context"
	"strings"

	"github.com/google/uuid"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"ledger/internal/apperr"
	"ledger/internal/dates"
	"ledger/internal/expenses"
	"ledger/internal/invoicing"
	"ledger/internal/mileage"
	"ledger/internal/timetracking"
)

type timeInput struct {
	ClientID  string `json:"client_id"`
	ProjectID string `json:"project_id,omitempty"`
	Date      string `json:"date,omitempty" jsonschema:"default today"`
	Duration  string `json:"duration" jsonschema:"hours such as 1.5, or 1:30, or 90m"`
	Note      string `json:"note,omitempty"`
	Billable  *bool  `json:"billable,omitempty" jsonschema:"default true"`
}

type expenseInput struct {
	Date     string `json:"date,omitempty" jsonschema:"default today"`
	Vendor   string `json:"vendor"`
	Category string `json:"category" jsonschema:"category name or id"`
	Amount   string `json:"amount" jsonschema:"total paid including tax, such as 12.50; negative for a refund"`
	Tax      string `json:"tax,omitempty" jsonschema:"the tax part of the amount"`
	ClientID string `json:"client_id,omitempty"`
	Note     string `json:"note,omitempty"`
}

// expenseChange leaves alone whatever is not given.
type expenseChange struct {
	ExpenseID string  `json:"expense_id"`
	Date      *string `json:"date,omitempty"`
	Vendor    *string `json:"vendor,omitempty"`
	Category  *string `json:"category,omitempty" jsonschema:"category name or id"`
	Amount    *string `json:"amount,omitempty" jsonschema:"total paid including tax, such as 12.50; negative for a refund"`
	Tax       *string `json:"tax,omitempty" jsonschema:"the tax part of the amount; empty string means none"`
	ClientID  *string `json:"client_id,omitempty" jsonschema:"empty string removes the client"`
	Note      *string `json:"note,omitempty" jsonschema:"empty string clears the note"`
}

type tripInput struct {
	Date     string `json:"date,omitempty" jsonschema:"default today"`
	Miles    string `json:"miles" jsonschema:"such as 12.4"`
	From     string `json:"from,omitempty"`
	To       string `json:"to,omitempty"`
	Purpose  string `json:"purpose,omitempty"`
	ClientID string `json:"client_id,omitempty"`
}

type draftLine struct {
	Description string `json:"description"`
	Quantity    string `json:"quantity,omitempty" jsonschema:"default 1"`
	UnitPrice   string `json:"unit_price" jsonschema:"such as 150.00; negative for a discount"`
	TaxName     string `json:"tax_name,omitempty"`
	TaxPercent  string `json:"tax_percent,omitempty" jsonschema:"such as 8.25"`
}

type unbilledRange struct {
	From string `json:"from"`
	To   string `json:"to"`
}

type draftInput struct {
	ClientID string         `json:"client_id"`
	IssuedOn string         `json:"issued_on,omitempty" jsonschema:"default today"`
	DueOn    string         `json:"due_on,omitempty" jsonschema:"default 30 days after issue"`
	Notes    string         `json:"notes,omitempty"`
	Lines    []draftLine    `json:"lines,omitempty" jsonschema:"give either lines or unbilled_time"`
	Unbilled *unbilledRange `json:"unbilled_time,omitempty" jsonschema:"bill the client's unbilled time between these dates"`
}

type paymentInput struct {
	InvoiceID string `json:"invoice_id"`
	Amount    string `json:"amount" jsonschema:"such as 500.00"`
	PaidOn    string `json:"paid_on,omitempty" jsonschema:"default today"`
	Method    string `json:"method,omitempty"`
	Note      string `json:"note,omitempty"`
}

type ruleInput struct {
	Vendor    string `json:"vendor"`
	Category  string `json:"category" jsonschema:"category name or id"`
	Amount    string `json:"amount"`
	Tax       string `json:"tax,omitempty"`
	ClientID  string `json:"client_id,omitempty"`
	Note      string `json:"note,omitempty"`
	Frequency string `json:"frequency" jsonschema:"weekly, monthly or yearly"`
	Interval  int    `json:"interval,omitempty" jsonschema:"every N periods; default 1"`
	StartsOn  string `json:"starts_on" jsonschema:"date of the first charge"`
	EndsOn    string `json:"ends_on,omitempty"`
}

// ruleChange leaves alone whatever is not given.
type ruleChange struct {
	RuleID    string  `json:"rule_id"`
	Vendor    *string `json:"vendor,omitempty"`
	Category  *string `json:"category,omitempty" jsonschema:"category name or id"`
	Amount    *string `json:"amount,omitempty"`
	Tax       *string `json:"tax,omitempty"`
	ClientID  *string `json:"client_id,omitempty" jsonschema:"empty string removes the client"`
	Note      *string `json:"note,omitempty"`
	Frequency *string `json:"frequency,omitempty" jsonschema:"weekly, monthly or yearly"`
	Interval  *int    `json:"interval,omitempty"`
	StartsOn  *string `json:"starts_on,omitempty"`
	EndsOn    *string `json:"ends_on,omitempty" jsonschema:"empty string removes the end date"`
}

type ruleRef struct {
	RuleID string `json:"rule_id"`
}

func (t tools) addWriteTools(s *sdk.Server) {
	add(s, "log_time", "Record time worked.", false, t.logTime)
	add(s, "create_expense", "Record an expense. A new vendor name is created.", false, t.createExpense)
	add(s, "update_expense", "Fix an expense that was recorded wrong. Only the given fields change. It cannot delete.", false, t.updateExpense)
	add(s, "log_trip", "Record a business trip.", false, t.logTrip)
	add(s, "draft_invoice", "Create a draft invoice from lines or from unbilled time. It is not sent.", false, t.draftInvoice)
	add(s, "record_payment", "Record money received on a sent invoice. No money moves.", false, t.recordPayment)
	add(s, "create_recurring_rule", "Add a repeating expense. A start date in the past also creates the missed charges at the next daily run.", false, t.createRule)
	add(s, "update_recurring_rule", "Change a repeating expense's future charges. Only the given fields change.", false, t.updateRule)
	add(s, "pause_recurring_rule", "Stop a repeating expense from creating charges. resume_recurring_rule restarts it.", false, t.pauseRule)
}

// category takes a name or an id.
func (t tools) category(ctx context.Context, s string) (uuid.UUID, error) {
	s = strings.TrimSpace(s)
	all, err := expenses.Categories(ctx, t.DB)
	if err != nil {
		return uuid.Nil, err
	}
	for _, c := range all {
		if strings.EqualFold(c.Name, s) || c.ID.String() == s {
			return c.ID, nil
		}
	}
	return uuid.Nil, apperr.Invalid("No such category. Use list_categories.")
}

func (t tools) logTime(ctx context.Context, in timeInput) (any, error) {
	today, err := t.today(ctx)
	if err != nil {
		return nil, err
	}
	e := timetracking.EntryInput{Note: in.Note, Billable: in.Billable == nil || *in.Billable}
	if e.ClientID, err = requiredID("client_id", in.ClientID); err != nil {
		return nil, err
	}
	if e.ProjectID, err = id("project_id", in.ProjectID); err != nil {
		return nil, err
	}
	if e.WorkDate, err = day("date", in.Date, today); err != nil {
		return nil, err
	}
	if e.DurationSeconds, err = timetracking.ParseDuration(in.Duration); err != nil {
		return nil, err
	}
	entryID, err := timetracking.Create(ctx, t.DB, e)
	if err != nil {
		return nil, err
	}
	saved, err := timetracking.Get(ctx, t.DB, entryID)
	if err != nil {
		return nil, err
	}
	return t.viewEntry(saved), nil
}

func (t tools) createExpense(ctx context.Context, in expenseInput) (any, error) {
	today, err := t.today(ctx)
	if err != nil {
		return nil, err
	}
	e := expenses.Input{Vendor: in.Vendor, Note: in.Note}
	if e.SpentOn, err = day("date", in.Date, today); err != nil {
		return nil, err
	}
	if e.CategoryID, err = t.category(ctx, in.Category); err != nil {
		return nil, err
	}
	if e.ClientID, err = id("client_id", in.ClientID); err != nil {
		return nil, err
	}
	if e.AmountCents, err = cents("amount", in.Amount); err != nil {
		return nil, err
	}
	if e.TaxCents, err = optionalCents("tax", in.Tax); err != nil {
		return nil, err
	}
	expenseID, err := expenses.Create(ctx, t.DB, e)
	if err != nil {
		return nil, err
	}
	saved, err := expenses.Get(ctx, t.DB, expenseID)
	if err != nil {
		return nil, err
	}
	return viewExpense(saved), nil
}

func (t tools) updateExpense(ctx context.Context, in expenseChange) (any, error) {
	expenseID, err := requiredID("expense_id", in.ExpenseID)
	if err != nil {
		return nil, err
	}
	old, err := expenses.Get(ctx, t.DB, expenseID)
	if err != nil {
		return nil, err
	}
	// expenses.Update replaces every field, so start from what is stored.
	e := expenses.Input{
		SpentOn: old.SpentOn, Vendor: old.Vendor, CategoryID: old.CategoryID, ClientID: old.ClientID,
		AmountCents: old.AmountCents, TaxCents: old.TaxCents, Note: old.Note,
		PaidBy: old.PaidBy, PaidBackOn: old.PaidBackOn,
	}
	if in.Date != nil {
		if e.SpentOn, err = day("date", *in.Date, old.SpentOn); err != nil {
			return nil, err
		}
	}
	if in.Vendor != nil {
		e.Vendor = *in.Vendor
	}
	if in.Note != nil {
		e.Note = *in.Note
	}
	if in.Category != nil {
		if e.CategoryID, err = t.category(ctx, *in.Category); err != nil {
			return nil, err
		}
	}
	if in.ClientID != nil {
		if e.ClientID, err = id("client_id", *in.ClientID); err != nil {
			return nil, err
		}
	}
	if in.Amount != nil {
		if e.AmountCents, err = cents("amount", *in.Amount); err != nil {
			return nil, err
		}
	}
	if in.Tax != nil {
		if e.TaxCents, err = optionalCents("tax", *in.Tax); err != nil {
			return nil, err
		}
	}
	if err := expenses.Update(ctx, t.DB, expenseID, e); err != nil {
		return nil, err
	}
	saved, err := expenses.Get(ctx, t.DB, expenseID)
	if err != nil {
		return nil, err
	}
	return viewExpense(saved), nil
}

func (t tools) logTrip(ctx context.Context, in tripInput) (any, error) {
	today, err := t.today(ctx)
	if err != nil {
		return nil, err
	}
	trip := mileage.TripInput{Miles: in.Miles, Origin: in.From, Destination: in.To, Purpose: in.Purpose}
	if trip.DrivenOn, err = day("date", in.Date, today); err != nil {
		return nil, err
	}
	if trip.ClientID, err = id("client_id", in.ClientID); err != nil {
		return nil, err
	}
	tripID, err := mileage.Create(ctx, t.DB, trip)
	if err != nil {
		return nil, err
	}
	saved, err := mileage.Get(ctx, t.DB, tripID)
	if err != nil {
		return nil, err
	}
	return viewTrip(saved), nil
}

func (t tools) draftInvoice(ctx context.Context, in draftInput) (any, error) {
	if (len(in.Lines) > 0) == (in.Unbilled != nil) {
		return nil, apperr.Invalid("Give either lines or unbilled_time.")
	}
	today, err := t.today(ctx)
	if err != nil {
		return nil, err
	}
	clientID, err := requiredID("client_id", in.ClientID)
	if err != nil {
		return nil, err
	}
	issued, err := day("issued_on", in.IssuedOn, today)
	if err != nil {
		return nil, err
	}
	due, err := day("due_on", in.DueOn, issued.AddDays(30))
	if err != nil {
		return nil, err
	}

	var invoiceID uuid.UUID
	if r := in.Unbilled; r != nil {
		from, err := day("unbilled_time.from", r.From, today)
		if err != nil {
			return nil, err
		}
		to, err := day("unbilled_time.to", r.To, today)
		if err != nil {
			return nil, err
		}
		invoiceID, err = invoicing.CreateFromUnbilledTime(ctx, t.DB, clientID, from, to,
			invoicing.DraftOptions{Now: t.Now(), IssuedOn: issued, DueOn: due, Notes: in.Notes})
		if err != nil {
			return nil, err
		}
	} else {
		lines := make([]invoicing.LineInput, 0, len(in.Lines))
		for _, l := range in.Lines {
			unit, err := cents("unit_price", l.UnitPrice)
			if err != nil {
				return nil, err
			}
			lines = append(lines, invoicing.LineInput{Description: l.Description, Quantity: l.Quantity,
				UnitCents: unit, TaxName: l.TaxName, TaxRate: l.TaxPercent})
		}
		invoiceID, err = invoicing.Create(ctx, t.DB, t.Now(),
			invoicing.Input{ClientID: clientID, IssuedOn: issued, DueOn: due, Notes: in.Notes, Lines: lines})
		if err != nil {
			return nil, err
		}
	}
	return t.invoice(ctx, invoiceID)
}

func (t tools) recordPayment(ctx context.Context, in paymentInput) (any, error) {
	today, err := t.today(ctx)
	if err != nil {
		return nil, err
	}
	invoiceID, err := requiredID("invoice_id", in.InvoiceID)
	if err != nil {
		return nil, err
	}
	p := invoicing.PaymentInput{Method: in.Method, Note: in.Note}
	if p.AmountCents, err = cents("amount", in.Amount); err != nil {
		return nil, err
	}
	if p.PaidOn, err = day("paid_on", in.PaidOn, today); err != nil {
		return nil, err
	}
	if _, err := invoicing.AddPayment(ctx, t.DB, invoiceID, p); err != nil {
		return nil, err
	}
	return t.invoice(ctx, invoiceID)
}

func (t tools) rule(ctx context.Context, ruleID uuid.UUID) (any, error) {
	r, err := expenses.GetRule(ctx, t.DB, ruleID)
	if err != nil {
		return nil, err
	}
	return viewRule(r), nil
}

func (t tools) createRule(ctx context.Context, in ruleInput) (any, error) {
	r := expenses.RuleInput{Vendor: in.Vendor, Note: in.Note, Frequency: in.Frequency, Interval: in.Interval}
	if r.Interval == 0 {
		r.Interval = 1
	}
	var err error
	if r.CategoryID, err = t.category(ctx, in.Category); err != nil {
		return nil, err
	}
	if r.ClientID, err = id("client_id", in.ClientID); err != nil {
		return nil, err
	}
	if r.AmountCents, err = cents("amount", in.Amount); err != nil {
		return nil, err
	}
	if r.TaxCents, err = optionalCents("tax", in.Tax); err != nil {
		return nil, err
	}
	// Blank dates stay zero; the domain rejects a missing start.
	if r.Anchor, err = day("starts_on", in.StartsOn, r.Anchor); err != nil {
		return nil, err
	}
	if r.EndsOn, err = day("ends_on", in.EndsOn, r.EndsOn); err != nil {
		return nil, err
	}
	ruleID, err := expenses.CreateRule(ctx, t.DB, r)
	if err != nil {
		return nil, err
	}
	return t.rule(ctx, ruleID)
}

func (t tools) updateRule(ctx context.Context, in ruleChange) (any, error) {
	ruleID, err := requiredID("rule_id", in.RuleID)
	if err != nil {
		return nil, err
	}
	old, err := expenses.GetRule(ctx, t.DB, ruleID)
	if err != nil {
		return nil, err
	}
	r := expenses.RuleInput{
		Vendor: old.Vendor, CategoryID: old.CategoryID, ClientID: old.ClientID,
		AmountCents: old.AmountCents, TaxCents: old.TaxCents, Note: old.Note,
		Frequency: old.Frequency, Interval: old.Interval, Anchor: old.Anchor, EndsOn: old.EndsOn,
	}
	if in.Vendor != nil {
		r.Vendor = *in.Vendor
	}
	if in.Note != nil {
		r.Note = *in.Note
	}
	if in.Frequency != nil {
		r.Frequency = *in.Frequency
	}
	if in.Interval != nil {
		r.Interval = *in.Interval
	}
	if in.Category != nil {
		if r.CategoryID, err = t.category(ctx, *in.Category); err != nil {
			return nil, err
		}
	}
	if in.ClientID != nil {
		if r.ClientID, err = id("client_id", *in.ClientID); err != nil {
			return nil, err
		}
	}
	if in.Amount != nil {
		if r.AmountCents, err = cents("amount", *in.Amount); err != nil {
			return nil, err
		}
	}
	if in.Tax != nil {
		if r.TaxCents, err = optionalCents("tax", *in.Tax); err != nil {
			return nil, err
		}
	}
	if in.StartsOn != nil {
		if r.Anchor, err = day("starts_on", *in.StartsOn, old.Anchor); err != nil {
			return nil, err
		}
	}
	if in.EndsOn != nil {
		var none dates.Date
		if r.EndsOn, err = day("ends_on", *in.EndsOn, none); err != nil {
			return nil, err
		}
	}
	if err := expenses.UpdateRule(ctx, t.DB, ruleID, r); err != nil {
		return nil, err
	}
	return t.rule(ctx, ruleID)
}

func (t tools) pauseRule(ctx context.Context, in ruleRef) (any, error) {
	ruleID, err := requiredID("rule_id", in.RuleID)
	if err != nil {
		return nil, err
	}
	if err := expenses.SetRuleActive(ctx, t.DB, ruleID, false); err != nil {
		return nil, err
	}
	return t.rule(ctx, ruleID)
}
