package controllers

import (
	"github.com/gofiber/fiber/v2"

	"ledger/internal/views"
)

func init() {
	Register(func(app fiber.Router, d Deps) {
		app.Get("/recurring", func(c *fiber.Ctx) error {
			return Render(c, views.Recurring())
		})
	})
}
