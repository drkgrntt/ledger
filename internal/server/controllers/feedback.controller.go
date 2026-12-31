package controllers

import (
	"net/url"

	"github.com/gofiber/fiber/v2"

	"ledger/internal/demo"
	"ledger/internal/server/middleware"
)

func init() {
	Register(func(app fiber.Router, d Deps) {
		// Behind the session like every route: the email comes from the signed-in
		// user, never from the request.
		app.Get("/feedback", func(c *fiber.Ctx) error {
			if d.Desk == nil || middleware.UserID(c) == demo.UserID {
				return fiber.ErrNotFound
			}
			email, err := d.Auth.Email(c.UserContext(), middleware.UserID(c))
			if err != nil {
				return err
			}
			// Only the path of the page they came from: a query could hold data.
			page := ""
			if from, err := url.Parse(c.Get(fiber.HeaderReferer)); err == nil {
				page = from.Path
			}
			link, err := d.Desk.Enter(email, page, d.Now())
			if err != nil {
				return err
			}
			return c.Redirect(link, fiber.StatusSeeOther)
		})
	})
}
