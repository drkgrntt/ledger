package controllers

import (
	"github.com/gofiber/fiber/v2"

	"ledger/internal/apperr"
	"ledger/internal/clients"
	"ledger/internal/demo"
	"ledger/internal/invoicing"
	"ledger/internal/server/middleware"
	"ledger/internal/views"
)

func init() {
	Register(func(app fiber.Router, d Deps) {
		h := invoiceHandlers{d}
		app.Get("/invoices/:id/email", h.emailForm)
		app.Post("/invoices/:id/email", h.email)
	})
}

func (h invoiceHandlers) emailForm(c *fiber.Ctx) error {
	return h.renderEmail(c, nil)
}

// renderEmail draws the send form. cause is a rejected send's error, shown with
// the submitted values.
func (h invoiceHandlers) renderEmail(c *fiber.Ctx, cause error) error {
	msg, ok := apperr.Message(cause)
	if cause != nil && !ok {
		return cause
	}
	id, err := ParamID(c, "id")
	if err != nil {
		return err
	}
	ctx := c.UserContext()
	v, err := invoicing.Get(ctx, h.d.DB, id)
	if err != nil {
		return err
	}
	if cause == nil && !v.CanEmail() {
		return c.Redirect("/invoices/"+id.String(), fiber.StatusSeeOther)
	}
	client, err := clients.Get(ctx, h.d.DB, v.ClientID)
	if err != nil {
		return err
	}
	biz, err := h.d.Settings.Get(ctx)
	if err != nil {
		return err
	}
	e := invoicing.DefaultEmail(v, biz.Name, client.Email)
	if cause != nil {
		e = submittedEmail(c)
		c.Status(fiber.StatusUnprocessableEntity)
	}
	return Render(c, views.InvoiceEmail(views.InvoiceEmailData{
		ID: id.String(), Number: v.Number, To: e.To, Subject: e.Subject, Message: e.Message,
		ReplyTo: biz.Email, Error: msg, Configured: h.d.Mail != nil,
		Demo: middleware.OrgID(c) == demo.OrgID,
	}))
}

func submittedEmail(c *fiber.Ctx) invoicing.Email {
	return invoicing.Email{To: c.FormValue("to"), Subject: c.FormValue("subject"), Message: c.FormValue("message")}
}

func (h invoiceHandlers) email(c *fiber.Ctx) error {
	id, err := ParamID(c, "id")
	if err != nil {
		return err
	}
	if err := invoicing.Send(c.UserContext(), h.d.DB, h.d.Mail, id, h.d.Now(), submittedEmail(c)); err != nil {
		return h.renderEmail(c, err)
	}
	return c.Redirect("/invoices/"+id.String()+"?emailed=1", fiber.StatusSeeOther)
}
