package middleware

import (
	"github.com/gofiber/fiber/v2"

	"ledger/internal/theme"
)

// Theme passes the theme cookie to the views, signed in or not.
func Theme() fiber.Handler {
	return func(c *fiber.Ctx) error {
		if v := theme.Parse(c.Cookies(theme.Cookie)); v != "" {
			c.SetUserContext(theme.With(c.UserContext(), v))
		}
		return c.Next()
	}
}
