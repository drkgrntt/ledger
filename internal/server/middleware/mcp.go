package middleware

import (
	"time"

	"github.com/gofiber/fiber/v2"
)

// MCPPath skips the session and Origin middleware: its handler authenticates
// with a bearer token. The match is exact.
const MCPPath = "/mcp"

// OriginMatches reports whether a request's Origin header is the app's own.
func OriginMatches(baseURL, header string) bool {
	return origin(header) != "" && origin(header) == origin(baseURL)
}

// FailureLimiter blocks a client after max failures in a window. Successes are
// not counted.
type FailureLimiter struct {
	l   windowLimiter
	now func() time.Time
}

func NewFailureLimiter(max int, window time.Duration, now func() time.Time) *FailureLimiter {
	return &FailureLimiter{l: windowLimiter{max: max, window: window, hits: map[string]*hitWindow{}}, now: now}
}

// Blocked reports whether the client has used up its failures.
func (f *FailureLimiter) Blocked(c *fiber.Ctx) bool {
	f.l.mu.Lock()
	defer f.l.mu.Unlock()
	h := f.l.hits[clientKey(c)]
	return h != nil && f.now().Sub(h.start) < f.l.window && h.count >= f.l.max
}

// Fail counts one failure.
func (f *FailureLimiter) Fail(c *fiber.Ctx) { f.l.allow(clientKey(c), f.now()) }
