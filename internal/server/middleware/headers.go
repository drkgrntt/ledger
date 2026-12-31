package middleware

import (
	"github.com/gofiber/fiber/v2"

	"github.com/drkgrntt/appkit/httpx"
)

// SecurityHeaders sets the response headers. HSTS needs HTTPS, so it is off
// locally.
func SecurityHeaders(hsts bool) fiber.Handler {
	return httpx.SecurityHeaders(httpx.HeaderConfig{HSTS: hsts})
}

// FormActionCSP is the site's policy with the form's origin allowed for form
// posts. Only the request-access page uses it.
func FormActionCSP(formURL string) string {
	o := httpx.Origin(formURL)
	if o == "" {
		return httpx.CSP
	}
	return httpx.FormActionCSP(o)
}

// AllowTurnstile lets the current page load Cloudflare's human check. Call it
// after the page's policy is set.
func AllowTurnstile(c *fiber.Ctx) { httpx.AllowTurnstile(c) }
