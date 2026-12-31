package middleware

import (
	"time"

	"github.com/gofiber/fiber/v2"

	"ledger/internal/dates"
)

// ZoneCookie holds the browser's timezone name, set by static/js/tz.js.
const ZoneCookie = "tz"

// BrowserZone makes the request work in the browser's timezone. The value is the
// client's own, so it goes nowhere but LoadLocation.
func BrowserZone(c *fiber.Ctx) error {
	name := c.Cookies(ZoneCookie)
	// "" and "Local" load as whatever the server is.
	if name == "" || name == "Local" || len(name) > 64 {
		return c.Next()
	}
	if loc, err := time.LoadLocation(name); err == nil {
		c.SetUserContext(dates.WithLocation(c.UserContext(), loc))
	}
	return c.Next()
}
