package middleware

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/gofiber/fiber/v2"
)

// SameOrigin rejects writes that don't come from the app's own pages. It reads
// Origin, falling back to Referer; a request with neither is rejected.
func SameOrigin(baseURL string) (fiber.Handler, error) {
	want := origin(baseURL)
	if want == "" {
		return nil, fmt.Errorf("APP_BASE_URL %q must be a URL such as https://books.example.com", baseURL)
	}
	return func(c *fiber.Ctx) error {
		// MCP takes a bearer token, never a cookie, and checks Origin itself.
		if c.Path() == MCPPath {
			return c.Next()
		}
		switch c.Method() {
		case fiber.MethodGet, fiber.MethodHead, fiber.MethodOptions, fiber.MethodTrace:
			return c.Next()
		}
		from := c.Get(fiber.HeaderOrigin)
		if from == "" {
			from = c.Get(fiber.HeaderReferer)
		}
		if origin(from) != want {
			return fiber.NewError(fiber.StatusForbidden, "Cross-origin request refused.")
		}
		return c.Next()
	}, nil
}

// origin is "scheme://host" with default ports dropped, or "" if raw has none.
func origin(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return ""
	}
	scheme, host := strings.ToLower(u.Scheme), strings.ToLower(u.Host)
	switch scheme {
	case "http":
		host = strings.TrimSuffix(host, ":80")
	case "https":
		host = strings.TrimSuffix(host, ":443")
	default:
		return ""
	}
	return scheme + "://" + host
}
