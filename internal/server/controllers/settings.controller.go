package controllers

import (
	"errors"

	"github.com/gofiber/fiber/v2"

	"github.com/drkgrntt/appkit/theme"

	"ledger/internal/apperr"
	"ledger/internal/auth"
	"ledger/internal/demo"
	"ledger/internal/server/middleware"
	"ledger/internal/views"
)

func init() {
	Register(func(app fiber.Router, d Deps) {
		page := func(c *fiber.Ctx, data views.SettingsData) error {
			data.Demo = middleware.OrgID(c) == demo.OrgID
			return Render(c, views.Settings(data))
		}

		app.Get("/settings", func(c *fiber.Ctx) error { return page(c, views.SettingsData{}) })

		// Renames the org the session is working in; nothing the client sends
		// picks which one.
		app.Post("/settings/organization", middleware.RequireOwner(d), func(c *fiber.Ctx) error {
			typed := c.FormValue("name")
			err := d.Auth.RenameOrg(c.UserContext(), middleware.UserID(c), middleware.OrgID(c), typed)
			if errors.Is(err, auth.ErrNotOwner) {
				return fiber.NewError(fiber.StatusForbidden, "Only an owner of this org can do that.")
			}
			if msg, ok := apperr.Message(err); ok {
				c.Status(fiber.StatusUnprocessableEntity)
				return page(c, views.SettingsData{OrgName: typed, Error: msg})
			}
			if err != nil {
				return err
			}
			return c.Redirect("/settings", fiber.StatusSeeOther)
		})

		// The choice is a cookie for this browser, so it needs no role.
		app.Post(theme.Path, theme.Handler(d.SecureCookies, d.Now))
	})
}
