package mcp

import (
	"context"
	"strings"

	"github.com/google/uuid"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"ledger/internal/apperr"
	"ledger/internal/clients"
	"ledger/internal/dates"
	"ledger/internal/expenses"
	"ledger/internal/invoicing"
	"ledger/internal/mileage"
)

// API tokens and the account have no tools: a token must not be able to widen
// its own access. The business email and payment instructions are web-only, so
// a model that is tricked cannot redirect replies or money.

type voidInput struct {
	InvoiceID string `json:"invoice_id"`
	Number    string `json:"number" jsonschema:"the invoice's number, to confirm which one"`
}

type newClient struct {
	Name    string `json:"name"`
	Contact string `json:"contact,omitempty"`
	Email   string `json:"email,omitempty" jsonschema:"where invoices are sent"`
	Address string `json:"address,omitempty"`
	Rate    string `json:"default_hourly_rate,omitempty" jsonschema:"such as 150.00; default 0"`
}

// settingsView has no payment instructions: they hold bank details.
type settingsView struct {
	Name              string `json:"name"`
	Address           string `json:"address"`
	Email             string `json:"email"`
	Timezone          string `json:"timezone"`
	NextInvoiceNumber int64  `json:"next_invoice_number"`
}

// settingsChange leaves alone whatever is not given.
type settingsChange struct {
	Name              *string `json:"name,omitempty"`
	Address           *string `json:"address,omitempty"`
	Timezone          *string `json:"timezone,omitempty" jsonschema:"such as America/Chicago"`
	NextInvoiceNumber *int64  `json:"next_invoice_number,omitempty" jsonschema:"can only move forward, permanently"`
}

type newCategory struct {
	Name          string `json:"name"`
	ScheduleCLine string `json:"schedule_c_line,omitempty"`
}

type categoryChange struct {
	Category      string  `json:"category" jsonschema:"current name or id"`
	Name          *string `json:"name,omitempty"`
	ScheduleCLine *string `json:"schedule_c_line,omitempty"`
}

type newRate struct {
	EffectiveFrom string `json:"effective_from" jsonschema:"first date the rate applies"`
	CentsPerMile  string `json:"cents_per_mile" jsonschema:"such as 72.5"`
}

type rateChange struct {
	RateID        string  `json:"rate_id"`
	EffectiveFrom *string `json:"effective_from,omitempty"`
	CentsPerMile  *string `json:"cents_per_mile,omitempty"`
}

type rateView struct {
	ID            uuid.UUID `json:"id"`
	EffectiveFrom string    `json:"effective_from"`
	CentsPerMile  string    `json:"cents_per_mile"`
}

type none struct{}

func (t tools) addAdminReadTools(s *sdk.Server) {
	add(s, "get_business_settings", "Business profile used on invoices, timezone and next invoice number.", true, t.getSettings)
	add(s, "list_mileage_rates", "Mileage rates, newest first.", true, t.listRates)
}

func (t tools) addAdminWriteTools(s *sdk.Server) {
	addDestructive(s, "resume_recurring_rule", "Restart a paused repeating expense. Every charge missed while paused is created at the next daily run.", t.resumeRule)
	add(s, "create_client", "Add a client.", false, t.createClient)
	addDestructive(s, "void_invoice", "Void an invoice and release its time entries. Cannot be undone, so confirm with the user first. Refused if it has payments.", t.voidInvoice)
	addDestructive(s, "update_business_settings", "Change the business profile. Only the given fields change. Email and payment instructions are changed in the web app.", t.updateSettings)
	add(s, "create_category", "Add an expense category.", false, t.createCategory)
	addDestructive(s, "update_category", "Rename an expense category or change its tax line. Only the given fields change.", t.updateCategory)
	add(s, "create_mileage_rate", "Add a mileage rate from a date.", false, t.createRate)
	addDestructive(s, "update_mileage_rate", "Correct a mileage rate. Changes past deductions too. Only the given fields change.", t.updateRate)
}

func (t tools) resumeRule(ctx context.Context, in ruleRef) (any, error) {
	ruleID, err := requiredID("rule_id", in.RuleID)
	if err != nil {
		return nil, err
	}
	if err := expenses.SetRuleActive(ctx, t.DB, ruleID, true); err != nil {
		return nil, err
	}
	return t.rule(ctx, ruleID)
}

func (t tools) createClient(ctx context.Context, in newClient) (any, error) {
	rate, err := optionalCents("default_hourly_rate", in.Rate)
	if err != nil {
		return nil, err
	}
	c, err := clients.Create(ctx, t.DB, clients.Input{Name: in.Name, Contact: in.Contact,
		Email: in.Email, Address: in.Address, DefaultRateCents: rate})
	if err != nil {
		return nil, err
	}
	return clientView{ID: c.ID, Name: c.Name, Contact: c.Contact, Email: c.Email, Rate: cash(c.DefaultRateCents)}, nil
}

func (t tools) voidInvoice(ctx context.Context, in voidInput) (any, error) {
	invoiceID, err := requiredID("invoice_id", in.InvoiceID)
	if err != nil {
		return nil, err
	}
	inv, err := invoicing.Get(ctx, t.DB, invoiceID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.Number) != viewInvoice(inv, dates.Date{}).Number {
		return nil, apperr.Invalid("number does not match this invoice.")
	}
	if err := invoicing.Void(ctx, t.DB, invoiceID); err != nil {
		return nil, err
	}
	return t.invoice(ctx, invoiceID)
}

func (t tools) getSettings(ctx context.Context, _ none) (any, error) {
	v, err := t.Settings.Get(ctx)
	if err != nil {
		return nil, err
	}
	return settingsView{v.Name, v.Address, v.Email, v.Timezone, v.NextInvoiceNumber}, nil
}

// set overwrites dst when a new value was given.
func set[T any](dst *T, v *T) {
	if v != nil {
		*dst = *v
	}
}

func (t tools) updateSettings(ctx context.Context, in settingsChange) (any, error) {
	v, err := t.Settings.Get(ctx)
	if err != nil {
		return nil, err
	}
	set(&v.Name, in.Name)
	set(&v.Address, in.Address)
	set(&v.Timezone, in.Timezone)
	set(&v.NextInvoiceNumber, in.NextInvoiceNumber)
	if err := t.Settings.Update(ctx, v); err != nil {
		return nil, err
	}
	return t.getSettings(ctx, none{})
}

func (t tools) viewCategory(ctx context.Context, categoryID uuid.UUID) (any, error) {
	c, err := expenses.GetCategory(ctx, t.DB, categoryID)
	if err != nil {
		return nil, err
	}
	return struct {
		ID            uuid.UUID `json:"id"`
		Name          string    `json:"name"`
		ScheduleCLine string    `json:"schedule_c_line"`
	}{c.ID, c.Name, c.ScheduleCLine}, nil
}

func (t tools) createCategory(ctx context.Context, in newCategory) (any, error) {
	categoryID, err := expenses.CreateCategory(ctx, t.DB,
		expenses.CategoryInput{Name: in.Name, ScheduleCLine: in.ScheduleCLine})
	if err != nil {
		return nil, err
	}
	return t.viewCategory(ctx, categoryID)
}

func (t tools) updateCategory(ctx context.Context, in categoryChange) (any, error) {
	categoryID, err := t.category(ctx, in.Category)
	if err != nil {
		return nil, err
	}
	old, err := expenses.GetCategory(ctx, t.DB, categoryID)
	if err != nil {
		return nil, err
	}
	v := expenses.CategoryInput{Name: old.Name, ScheduleCLine: old.ScheduleCLine}
	set(&v.Name, in.Name)
	set(&v.ScheduleCLine, in.ScheduleCLine)
	if err := expenses.UpdateCategory(ctx, t.DB, categoryID, v); err != nil {
		return nil, err
	}
	return t.viewCategory(ctx, categoryID)
}

func (t tools) listRates(ctx context.Context, in pageOnly) (any, error) {
	all, err := mileage.Rates(ctx, t.DB)
	if err != nil {
		return nil, err
	}
	all, page, more := slicePage(all, in.Page)
	out := make([]rateView, 0, len(all))
	for _, r := range all {
		out = append(out, rateView{r.ID, r.EffectiveFrom.String(), r.CentsPerMile})
	}
	return list{out, page, more}, nil
}

func (t tools) viewRate(ctx context.Context, rateID uuid.UUID) (any, error) {
	r, err := mileage.GetRate(ctx, t.DB, rateID)
	if err != nil {
		return nil, err
	}
	return rateView{r.ID, r.EffectiveFrom.String(), r.CentsPerMile}, nil
}

func (t tools) createRate(ctx context.Context, in newRate) (any, error) {
	r := mileage.RateInput{CentsPerMile: in.CentsPerMile}
	var err error
	// A blank date stays zero; the domain rejects it.
	if r.EffectiveFrom, err = day("effective_from", in.EffectiveFrom, r.EffectiveFrom); err != nil {
		return nil, err
	}
	rateID, err := mileage.CreateRate(ctx, t.DB, r)
	if err != nil {
		return nil, err
	}
	return t.viewRate(ctx, rateID)
}

func (t tools) updateRate(ctx context.Context, in rateChange) (any, error) {
	rateID, err := requiredID("rate_id", in.RateID)
	if err != nil {
		return nil, err
	}
	old, err := mileage.GetRate(ctx, t.DB, rateID)
	if err != nil {
		return nil, err
	}
	r := mileage.RateInput{EffectiveFrom: old.EffectiveFrom, CentsPerMile: old.CentsPerMile}
	set(&r.CentsPerMile, in.CentsPerMile)
	if in.EffectiveFrom != nil {
		if r.EffectiveFrom, err = day("effective_from", *in.EffectiveFrom, old.EffectiveFrom); err != nil {
			return nil, err
		}
	}
	if err := mileage.UpdateRate(ctx, t.DB, rateID, r); err != nil {
		return nil, err
	}
	return t.viewRate(ctx, rateID)
}
