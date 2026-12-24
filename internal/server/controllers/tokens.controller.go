package controllers

import (
	"github.com/gofiber/fiber/v2"

	"ledger/internal/apitokens"
	"ledger/internal/apperr"
	"ledger/internal/server/middleware"
	"ledger/internal/views"
)

func init() {
	Register(func(app fiber.Router, d Deps) {
		const base = "/settings/tokens"

		// API tokens decide who can reach the org's data, so only an owner
		// manages them.
		app.Use(base, middleware.RequireOwner(d))

		// page renders the list; data carries the form or a just-made token.
		page := func(c *fiber.Ctx, data views.TokensData) error {
			loc, err := d.Settings.Location(c.UserContext())
			if err != nil {
				return err
			}
			if data.Tokens, err = apitokens.List(c.UserContext(), d.DB); err != nil {
				return err
			}
			data.Location = loc
			return Render(c, views.Tokens(data))
		}

		app.Get(base, func(c *fiber.Ctx) error { return page(c, views.TokensData{}) })

		// The token is rendered straight from the POST, not after a redirect, so
		// it is never put in a URL or cookie.
		app.Post(base, func(c *fiber.Ctx) error {
			data := views.TokensData{Name: c.FormValue("name"), CanWrite: c.FormValue("can_write") != ""}
			secret, err := apitokens.Create(c.UserContext(), d.DB, data.Name, data.CanWrite)
			if msg, ok := apperr.Message(err); ok {
				data.Error = msg
				c.Status(fiber.StatusUnprocessableEntity)
				return page(c, data)
			}
			if err != nil {
				return err
			}
			return page(c, views.TokensData{Created: secret})
		})

		load := func(c *fiber.Ctx) (apitokens.Token, error) {
			id, err := ParamID(c, "id")
			if err != nil {
				return apitokens.Token{}, err
			}
			return apitokens.Get(c.UserContext(), d.DB, id)
		}

		app.Get(base+"/:id/revoke", func(c *fiber.Ctx) error {
			t, err := load(c)
			if err != nil {
				return err
			}
			return Render(c, views.ExpensesConfirm("/settings", "Revoke token",
				"Revoke the token "+t.Name+"? Anything using it stops working.", base+"/"+t.ID.String()+"/revoke", base))
		})

		app.Post(base+"/:id/revoke", func(c *fiber.Ctx) error {
			t, err := load(c)
			if err != nil {
				return err
			}
			if err := apitokens.Revoke(c.UserContext(), d.DB, t.ID, d.Now()); err != nil {
				return err
			}
			return c.Redirect(base, fiber.StatusSeeOther)
		})
	})
}
