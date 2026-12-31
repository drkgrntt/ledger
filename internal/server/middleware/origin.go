package middleware

import (
	"github.com/gofiber/fiber/v2"

	"github.com/drkgrntt/appkit/httpx"
)

// SameOrigin rejects writes that don't come from the app's own pages.
func SameOrigin(baseURL string) (fiber.Handler, error) {
	return httpx.SameOrigin(baseURL, func(path string) bool {
		// MCP takes a bearer token, never a cookie, and checks Origin itself.
		return path == MCPPath
	})
}
