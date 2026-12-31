package middleware

import (
	"strings"

	"github.com/gofiber/fiber/v2"
)

// csp allows only this site's files: no inline scripts or styles.
const csp = "default-src 'self'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'; object-src 'none'"

// FormActionCSP is csp with one more origin allowed for form posts. Only the
// request-access page uses it, so the rest of the site keeps 'self' alone.
func FormActionCSP(formURL string) string {
	o := origin(formURL)
	if o == "" {
		return csp
	}
	return strings.Replace(csp, "form-action 'self'", "form-action 'self' "+o, 1)
}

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

// AllowTurnstile lets the current page load Cloudflare's human check. Call it
// after the page's policy is set.
func AllowTurnstile(c *fiber.Ctx) {
	const origin = "https://challenges.cloudflare.com"
	policy := string(c.Response().Header.Peek("Content-Security-Policy"))
	c.Set("Content-Security-Policy", strings.Replace(policy, "default-src 'self';",
		"default-src 'self'; script-src 'self' "+origin+"; frame-src "+origin+";", 1))
}
