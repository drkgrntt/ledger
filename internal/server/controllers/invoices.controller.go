package controllers

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"

	"ledger/internal/apperr"
	"ledger/internal/clients"
	"ledger/internal/dates"
	"ledger/internal/invoicing"
	"ledger/internal/money"
	"ledger/internal/views"
)

func init() {
	Register(func(app fiber.Router, d Deps) {
		h := invoiceHandlers{d}
		app.Get("/invoices", h.list)
		app.Get("/invoices/new", h.newForm)
		app.Post("/invoices", h.save)
		app.Get("/invoices/from-time", h.fromTimeForm)
		app.Post("/invoices/from-time", h.fromTime)
		app.Get("/invoices/:id", h.show)
		app.Get("/invoices/:id/edit", h.editForm)
		app.Get("/invoices/:id/pdf", h.pdf)
		app.Post("/invoices/:id", h.save)
		app.Post("/invoices/:id/delete", h.delete)
		app.Post("/invoices/:id/send", h.send)
		app.Post("/invoices/:id/void", h.void)
		app.Post("/invoices/:id/time", h.addTime)
		app.Post("/invoices/:id/payments", h.addPayment)
		app.Post("/invoices/:id/payments/:payment/delete", h.deletePayment)
	})
}

type invoiceHandlers struct{ d Deps }

// optionalID reads a client or line ID from a query or form. Blank is uuid.Nil.
func optionalID(s string) (uuid.UUID, error) {
	if s == "" {
		return uuid.Nil, nil
	}
	id, err := uuid.Parse(s)
	if err != nil {
		return uuid.Nil, apperr.ErrNotFound
	}
	return id, nil
}

// optionalDate reads a date input. Blank is the zero date.
func optionalDate(s string) (dates.Date, error) {
	if s == "" {
		return dates.Date{}, nil
	}
	v, err := dates.Parse(s)
	if err != nil {
		return v, apperr.Invalid("Enter dates as YYYY-MM-DD.")
	}
	return v, nil
}

func (h invoiceHandlers) today(c *fiber.Ctx) (dates.Date, error) {
	loc, err := h.d.Settings.Location(c.UserContext())
	if err != nil {
		return dates.Date{}, err
	}
	return dates.Today(h.d.Now(), loc), nil
}

// clientOptions is the active clients, plus the selected one if archived.
func (h invoiceHandlers) clientOptions(c *fiber.Ctx, selected string) ([]clients.Client, error) {
	all, err := clients.List(c.UserContext(), h.d.DB, true)
	if err != nil {
		return nil, err
	}
	var out []clients.Client
	for _, v := range all {
		if v.ArchivedAt == nil || v.ID.String() == selected {
			out = append(out, v)
		}
	}
	return out, nil
}

// newClient is the client a new invoice starts with: the one in the link, else
// the only active one.
func (h invoiceHandlers) newClient(c *fiber.Ctx) (string, error) {
	if id := c.Query("client_id"); id != "" {
		return id, nil
	}
	list, err := h.clientOptions(c, "")
	if err != nil || len(list) != 1 {
		return "", err
	}
	return list[0].ID.String(), nil
}

func (h invoiceHandlers) list(c *fiber.Ctx) error {
	clientID, err := optionalID(c.Query("client_id"))
	if err != nil {
		return err
	}
	number, _ := strconv.Atoi(c.Query("page")) // anything odd is page 1
	data := views.InvoiceListData{Status: c.Query("status"), ClientID: c.Query("client_id")}
	data.Page, err = invoicing.List(c.UserContext(), h.d.DB, h.d.Now(),
		invoicing.Filter{Status: data.Status, ClientID: clientID, Page: number})
	if err != nil {
		return err
	}
	// Archived clients still have invoices to look up.
	if data.Clients, err = clients.List(c.UserContext(), h.d.DB, true); err != nil {
		return err
	}
	return Render(c, views.InvoiceList(data))
}

const blankLines = 3

func (h invoiceHandlers) renderForm(c *fiber.Ctx, f views.InvoiceFormData) error {
	var err error
	if f.Clients, err = h.clientOptions(c, f.ClientID); err != nil {
		return err
	}
	return Render(c, views.InvoiceForm(f))
}

func (h invoiceHandlers) newForm(c *fiber.Ctx) error {
	today, err := h.today(c)
	if err != nil {
		return err
	}
	clientID, err := h.newClient(c)
	if err != nil {
		return err
	}
	return h.renderForm(c, views.InvoiceFormData{
		ClientID: clientID, IssuedOn: today.String(),
		Lines: make([]views.InvoiceFormLine, blankLines),
	})
}

func (h invoiceHandlers) editForm(c *fiber.Ctx) error {
	id, err := ParamID(c, "id")
	if err != nil {
		return err
	}
	v, err := invoicing.Get(c.UserContext(), h.d.DB, id)
	if err != nil {
		return err
	}
	if !v.Editable() {
		return c.Redirect("/invoices/"+id.String(), fiber.StatusSeeOther)
	}
	f := views.InvoiceFormData{
		ID: id.String(), Number: v.Number, ClientID: v.ClientID.String(),
		IssuedOn: v.IssuedOn.String(), DueOn: v.DueOn.String(), Notes: v.Notes,
	}
	for _, l := range v.Lines {
		f.Lines = append(f.Lines, views.InvoiceFormLine{
			ID: l.ID.String(), Description: l.Description,
			Quantity: invoicing.TrimDecimal(l.Quantity), Unit: money.Format(l.UnitCents),
			TaxName: l.TaxName, TaxRate: invoicing.TrimDecimal(l.TaxRate),
		})
	}
	f.Lines = append(f.Lines, views.InvoiceFormLine{})
	return h.renderForm(c, f)
}

// formLines reads the repeated line fields, skipping rows left blank.
func formLines(c *fiber.Ctx) []views.InvoiceFormLine {
	args := c.Request().PostArgs()
	column := func(name string) []string {
		var out []string
		for _, v := range args.PeekMulti(name) {
			out = append(out, string(v))
		}
		return out
	}
	at := func(col []string, i int) string {
		if i < len(col) {
			return col[i]
		}
		return ""
	}
	ids, desc, qty := column("line_id"), column("line_description"), column("line_quantity")
	unit, taxName, taxRate := column("line_unit"), column("line_tax_name"), column("line_tax_rate")

	var out []views.InvoiceFormLine
	for i := range desc {
		l := views.InvoiceFormLine{
			ID: at(ids, i), Description: at(desc, i), Quantity: at(qty, i),
			Unit: at(unit, i), TaxName: at(taxName, i), TaxRate: at(taxRate, i),
		}
		if strings.TrimSpace(l.Description+l.Quantity+l.Unit+l.TaxName+l.TaxRate) != "" {
			out = append(out, l)
		}
	}
	return out
}

func parseInvoiceForm(f views.InvoiceFormData) (invoicing.Input, error) {
	in := invoicing.Input{Notes: f.Notes}
	var err error
	if in.ClientID, err = optionalID(f.ClientID); err != nil {
		return in, err
	}
	if in.IssuedOn, err = optionalDate(f.IssuedOn); err != nil {
		return in, err
	}
	if in.DueOn, err = optionalDate(f.DueOn); err != nil {
		return in, err
	}
	for i, l := range f.Lines {
		id, err := optionalID(l.ID)
		if err != nil {
			return in, err
		}
		unit, err := money.Parse(l.Unit)
		if err != nil {
			return in, apperr.Invalid(fmt.Sprintf("Line %d: enter a unit price, such as 125.00.", i+1))
		}
		in.Lines = append(in.Lines, invoicing.LineInput{
			ID: id, Description: l.Description, Quantity: l.Quantity,
			UnitCents: unit, TaxName: l.TaxName, TaxRate: l.TaxRate,
		})
	}
	return in, nil
}

// save creates a draft, or updates one when the route has an ID.
func (h invoiceHandlers) save(c *fiber.Ctx) error {
	f := views.InvoiceFormData{
		ClientID: c.FormValue("client_id"), IssuedOn: c.FormValue("issued_on"),
		DueOn: c.FormValue("due_on"), Notes: c.FormValue("notes"), Lines: formLines(c),
	}
	var id uuid.UUID
	if c.Params("id") != "" {
		var err error
		if id, err = ParamID(c, "id"); err != nil {
			return err
		}
		v, err := invoicing.Get(c.UserContext(), h.d.DB, id)
		if err != nil {
			return err
		}
		f.ID, f.Number = id.String(), v.Number
	}

	in, err := parseInvoiceForm(f)
	if err == nil {
		if f.ID == "" {
			id, err = invoicing.Create(c.UserContext(), h.d.DB, h.d.Now(), in)
		} else {
			err = invoicing.Update(c.UserContext(), h.d.DB, h.d.Now(), id, in)
		}
	}
	if msg, ok := apperr.Message(err); ok {
		f.Error = msg
		if len(f.Lines) == 0 {
			f.Lines = make([]views.InvoiceFormLine, blankLines)
		}
		c.Status(fiber.StatusUnprocessableEntity)
		return h.renderForm(c, f)
	}
	if err != nil {
		return err
	}
	return c.Redirect("/invoices/"+id.String(), fiber.StatusSeeOther)
}

// timeRange is the default range offered: last month through today.
func (h invoiceHandlers) timeRange(c *fiber.Ctx) (from, to string, err error) {
	today, err := h.today(c)
	if err != nil {
		return "", "", err
	}
	y, m, _ := today.Time().Date()
	return dates.New(y, m-1, 1).String(), today.String(), nil
}

func (h invoiceHandlers) renderFromTime(c *fiber.Ctx, f views.InvoiceTimeData) error {
	var err error
	if f.Clients, err = h.clientOptions(c, f.ClientID); err != nil {
		return err
	}
	return Render(c, views.InvoiceFromTime(f))
}

func (h invoiceHandlers) fromTimeForm(c *fiber.Ctx) error {
	from, to, err := h.timeRange(c)
	if err != nil {
		return err
	}
	clientID, err := h.newClient(c)
	if err != nil {
		return err
	}
	return h.renderFromTime(c, views.InvoiceTimeData{ClientID: clientID, From: from, To: to})
}

func parseRange(c *fiber.Ctx) (from, to dates.Date, err error) {
	if from, err = optionalDate(c.FormValue("from")); err != nil {
		return
	}
	to, err = optionalDate(c.FormValue("to"))
	return
}

func (h invoiceHandlers) fromTime(c *fiber.Ctx) error {
	clientID, err := optionalID(c.FormValue("client_id"))
	if err != nil {
		return err
	}
	var id uuid.UUID
	from, to, err := parseRange(c)
	if err == nil {
		id, err = invoicing.CreateFromUnbilledTime(c.UserContext(), h.d.DB, clientID, from, to,
			invoicing.DraftOptions{Now: h.d.Now()})
	}
	if msg, ok := apperr.Message(err); ok {
		c.Status(fiber.StatusUnprocessableEntity)
		return h.renderFromTime(c, views.InvoiceTimeData{
			ClientID: c.FormValue("client_id"), From: c.FormValue("from"), To: c.FormValue("to"), Error: msg,
		})
	}
	if err != nil {
		return err
	}
	return c.Redirect("/invoices/"+id.String(), fiber.StatusSeeOther)
}

// renderShow draws the invoice page. cause is a rejected action's error, whose
// message is shown with the submitted values.
func (h invoiceHandlers) renderShow(c *fiber.Ctx, id uuid.UUID, cause error) error {
	msg, ok := apperr.Message(cause)
	if cause != nil && !ok {
		return cause
	}
	v, err := invoicing.Get(c.UserContext(), h.d.DB, id)
	if err != nil {
		return err
	}
	today, err := h.today(c)
	if err != nil {
		return err
	}
	from, to, err := h.timeRange(c)
	if err != nil {
		return err
	}
	data := views.InvoiceShowData{
		Invoice: v, Status: v.DisplayStatus(today), Error: msg,
		Amount: money.Format(v.BalanceCents()), PaidOn: today.String(), From: from, To: to,
		Emailed: cause == nil && c.Query("emailed") != "",
	}
	if cause != nil {
		keep := func(name string, into *string) {
			if c.Request().PostArgs().Has(name) {
				*into = c.FormValue(name)
			}
		}
		keep("amount", &data.Amount)
		keep("paid_on", &data.PaidOn)
		keep("method", &data.Method)
		keep("note", &data.Note)
		keep("from", &data.From)
		keep("to", &data.To)
		c.Status(fiber.StatusUnprocessableEntity)
	}
	return Render(c, views.InvoiceShow(data))
}

func (h invoiceHandlers) show(c *fiber.Ctx) error {
	id, err := ParamID(c, "id")
	if err != nil {
		return err
	}
	return h.renderShow(c, id, nil)
}

// act runs an action on an invoice, then returns to its page.
func (h invoiceHandlers) act(c *fiber.Ctx, do func(id uuid.UUID) error) error {
	id, err := ParamID(c, "id")
	if err != nil {
		return err
	}
	if err := do(id); err != nil {
		return h.renderShow(c, id, err)
	}
	return c.Redirect("/invoices/"+id.String(), fiber.StatusSeeOther)
}

func (h invoiceHandlers) send(c *fiber.Ctx) error {
	return h.act(c, func(id uuid.UUID) error {
		return invoicing.MarkSent(c.UserContext(), h.d.DB, id, h.d.Now())
	})
}

func (h invoiceHandlers) void(c *fiber.Ctx) error {
	return h.act(c, func(id uuid.UUID) error {
		return invoicing.Void(c.UserContext(), h.d.DB, id)
	})
}

func (h invoiceHandlers) delete(c *fiber.Ctx) error {
	id, err := ParamID(c, "id")
	if err != nil {
		return err
	}
	if err := invoicing.Delete(c.UserContext(), h.d.DB, id); err != nil {
		return h.renderShow(c, id, err)
	}
	return c.Redirect("/invoices", fiber.StatusSeeOther)
}

func (h invoiceHandlers) addTime(c *fiber.Ctx) error {
	return h.act(c, func(id uuid.UUID) error {
		from, to, err := parseRange(c)
		if err != nil {
			return err
		}
		return invoicing.AddUnbilledTime(c.UserContext(), h.d.DB, id, from, to)
	})
}

func (h invoiceHandlers) addPayment(c *fiber.Ctx) error {
	return h.act(c, func(id uuid.UUID) error {
		amount, err := money.Parse(c.FormValue("amount"))
		if err != nil {
			return apperr.Invalid("Enter an amount, such as 125.00.")
		}
		paidOn, err := optionalDate(c.FormValue("paid_on"))
		if err != nil {
			return err
		}
		_, err = invoicing.AddPayment(c.UserContext(), h.d.DB, id, invoicing.PaymentInput{
			AmountCents: amount, PaidOn: paidOn, Method: c.FormValue("method"), Note: c.FormValue("note"),
		})
		return err
	})
}

func (h invoiceHandlers) deletePayment(c *fiber.Ctx) error {
	paymentID, err := ParamID(c, "payment")
	if err != nil {
		return err
	}
	return h.act(c, func(id uuid.UUID) error {
		return invoicing.DeletePayment(c.UserContext(), h.d.DB, id, paymentID)
	})
}

func (h invoiceHandlers) pdf(c *fiber.Ctx) error {
	id, err := ParamID(c, "id")
	if err != nil {
		return err
	}
	b, name, err := invoicing.PDF(c.UserContext(), h.d.DB, id)
	if err != nil {
		return err
	}
	c.Set(fiber.HeaderContentType, "application/pdf")
	c.Set(fiber.HeaderContentDisposition, `attachment; filename="`+name+`"`)
	return c.Send(b)
}
