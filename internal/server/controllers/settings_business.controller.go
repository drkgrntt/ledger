package controllers

import (
	"strconv"
	"strings"

	"github.com/gofiber/fiber/v2"

	"ledger/internal/apperr"
	"ledger/internal/server/middleware"
	"ledger/internal/views"
)

func init() {
	Register(func(app fiber.Router, d Deps) {
		// The business profile is the org's, so only an owner changes it.
		app.Use("/settings/business", middleware.RequireOwner(d))

		app.Get("/settings/business", func(c *fiber.Ctx) error {
			v, err := d.Settings.Get(c.UserContext())
			if err != nil {
				return err
			}
			number := strconv.FormatInt(v.NextInvoiceNumber, 10)
			return Render(c, views.BusinessSettings(views.BusinessSettingsData{
				Name: v.Name, Address: v.Address, Email: v.Email,
				PaymentInstructions: v.PaymentInstructions, Timezone: v.Timezone,
				NextNumber: number, NextNumberWas: number, Saved: c.Query("saved") != "",
			}))
		})

		app.Post("/settings/business", func(c *fiber.Ctx) error {
			form := views.BusinessSettingsData{
				Name: c.FormValue("name"), Address: c.FormValue("address"), Email: c.FormValue("email"),
				PaymentInstructions: c.FormValue("payment_instructions"), Timezone: c.FormValue("timezone"),
				NextNumber: c.FormValue("next_invoice_number"), NextNumberWas: c.FormValue("next_invoice_number_was"),
			}
			v, err := d.Settings.Get(c.UserContext())
			if err != nil {
				return err
			}
			v.Name, v.Address, v.Email = form.Name, form.Address, form.Email
			v.PaymentInstructions, v.Timezone = form.PaymentInstructions, form.Timezone
			// An untouched number keeps the stored one, which may have moved on
			// since the form was loaded.
			if form.NextNumber != form.NextNumberWas {
				v.NextInvoiceNumber, err = strconv.ParseInt(strings.TrimSpace(form.NextNumber), 10, 64)
				if err != nil {
					err = apperr.Invalid("The next invoice number must be a whole number.")
				}
			}
			if err == nil {
				err = d.Settings.Update(c.UserContext(), v)
			}
			if msg, ok := apperr.Message(err); ok {
				form.Error = msg
				c.Status(fiber.StatusUnprocessableEntity)
				return Render(c, views.BusinessSettings(form))
			}
			if err != nil {
				return err
			}
			return c.Redirect("/settings/business?saved=1", fiber.StatusSeeOther)
		})
	})
}
