package controllers

import (
	"time"

	"github.com/gofiber/fiber/v2"

	"ledger/internal/theme"
	"ledger/internal/views"
)

func init() {
	Register(func(app fiber.Router, d Deps) {
		app.Get("/settings", func(c *fiber.Ctx) error {
			return Render(c, views.Settings())
		})

		// The choice only changes how pages look for this browser, so it lives in
		// a cookie and needs no role.
		app.Post("/settings/theme", func(c *fiber.Ctx) error {
			value := theme.Parse(c.FormValue("theme"))
			cookie := &fiber.Cookie{Name: theme.Cookie, Value: value, Path: "/", HTTPOnly: true, Secure: d.SecureCookies,
				SameSite: fiber.CookieSameSiteLaxMode, Expires: d.Now().AddDate(1, 0, 0)}
			if value == "" { // System: forget the choice
				cookie.Expires = time.Unix(0, 0)
			}
			c.Cookie(cookie)
			return c.Redirect("/settings", fiber.StatusSeeOther)
		})
	})
}
