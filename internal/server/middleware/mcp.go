package middleware

import (
	"time"

	"github.com/drkgrntt/appkit/httpx"
)

// MCPPath skips the session and Origin middleware: its handler authenticates
// with a bearer token. The match is exact.
const MCPPath = "/mcp"

// OriginMatches reports whether a request's Origin header is the app's own.
func OriginMatches(baseURL, header string) bool { return httpx.OriginMatches(baseURL, header) }

// FailureLimiter blocks a client after max failures in a window.
type FailureLimiter = httpx.FailureLimiter

// NewFailureLimiter makes a FailureLimiter.
func NewFailureLimiter(max int, window time.Duration, now func() time.Time) *FailureLimiter {
	return httpx.NewFailureLimiter(max, window, now)
}
