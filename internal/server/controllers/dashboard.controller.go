package controllers

import (
	"github.com/gofiber/fiber/v2"

	"ledger/internal/timetracking"
	"ledger/internal/views"
)

func init() {
	Register(func(app fiber.Router, d Deps) {
		app.Get("/", func(c *fiber.Ctx) error {
			running, err := timetracking.Running(c.UserContext(), d.DB)
			if err != nil {
				return err
			}
			return Render(c, views.Dashboard(views.NewTimeTimer(running, d.Now())))
		})
	})
}
