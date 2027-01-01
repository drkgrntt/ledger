package middleware

import (
	"github.com/gofiber/fiber/v2"

	"github.com/drkgrntt/appkit/httpx"
	"github.com/drkgrntt/appkit/mcpauth"
	"github.com/drkgrntt/appkit/oauth"
)

// SameOrigin rejects writes that don't come from the app's own pages.
func SameOrigin(baseURL string) (fiber.Handler, error) {
	return httpx.SameOrigin(baseURL, func(path string) bool {
		// MCP takes a bearer token, never a cookie, and checks Origin itself.
		// A connector's server registers and gets tokens with no cookie either.
		return mcpauth.IsPath(path) || oauth.CookieFree(path)
	})
}
