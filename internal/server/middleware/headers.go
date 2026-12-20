package middleware

import (
	"strings"

	"github.com/gofiber/fiber/v2"
)

// csp allows only this site's files: no inline scripts or styles.
const csp = "default-src 'self'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'; object-src 'none'"

// SecurityHeaders sets the response headers. HSTS needs HTTPS, so it is off
// locally.
func SecurityHeaders(hsts bool) fiber.Handler {
	return func(c *fiber.Ctx) error {
		c.Set("X-Content-Type-Options", "nosniff")
		c.Set("X-Frame-Options", "DENY")
		c.Set("Referrer-Policy", "same-origin")
		c.Set("Content-Security-Policy", csp)
		if hsts {
			c.Set("Strict-Transport-Security", "max-age=31536000")
		}
		// Financial pages should not stay in browser or proxy caches.
		if !strings.HasPrefix(c.Path(), "/static/") {
			c.Set("Cache-Control", "no-store")
		}
		return c.Next()
	}
}
