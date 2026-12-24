package middleware

import (
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v2"
)

// RateLimit allows max requests per window per client, then answers 429. Counts
// are in memory only; a restart clears them.
func RateLimit(max int, window time.Duration, now func() time.Time) fiber.Handler {
	l := &windowLimiter{max: max, window: window, hits: map[string]*hitWindow{}}
	return func(c *fiber.Ctx) error {
		if !l.allow(clientKey(c), now()) {
			return fiber.NewError(fiber.StatusTooManyRequests, "Too many tries. Wait a few minutes and try again.")
		}
		return c.Next()
	}
}

type hitWindow struct {
	start time.Time
	count int
}

type windowLimiter struct {
	mu     sync.Mutex
	max    int
	window time.Duration
	hits   map[string]*hitWindow
}

func (l *windowLimiter) allow(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	// Drop expired windows so the map can't grow without bound.
	if len(l.hits) > 10000 {
		for k, h := range l.hits {
			if now.Sub(h.start) >= l.window {
				delete(l.hits, k)
			}
		}
	}

	h := l.hits[key]
	if h == nil || now.Sub(h.start) >= l.window {
		l.hits[key] = &hitWindow{start: now, count: 1}
		return true
	}
	h.count++
	return h.count <= l.max
}

// clientKey trusts X-Real-IP because nginx sets it and the server only listens
// on loopback. The socket address alone would always be the proxy's.
func clientKey(c *fiber.Ctx) string {
	if ip := strings.TrimSpace(c.Get("X-Real-IP")); ip != "" {
		return ip
	}
	return c.IP()
}

// refund takes back one hit counted by allow.
func (l *windowLimiter) refund(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if h := l.hits[key]; h != nil && h.count > 0 {
		h.count--
	}
}

// Budget caps failed attempts per key (one account's email), for guessing spread
// across many addresses, and across all keys together as a backstop. With many
// accounts a single shared cap would let one attacker lock everyone out, so the
// cap that bites is per account.
type Budget struct {
	perKey, all windowLimiter
	now         func() time.Time
}

func NewBudget(perKey, backstop int, window time.Duration, now func() time.Time) *Budget {
	return &Budget{
		perKey: windowLimiter{max: perKey, window: window, hits: map[string]*hitWindow{}},
		all:    windowLimiter{max: backstop, window: window, hits: map[string]*hitWindow{}},
		now:    now,
	}
}

// Take counts an attempt before it is made, so a burst can't slip past the cap.
// It reports false when the key or the backstop has none left.
func (b *Budget) Take(key string) bool {
	now := b.now()
	okKey := b.perKey.allow(key, now)
	okAll := b.all.allow("", now)
	return okKey && okAll
}

// Refund returns an attempt that turned out to be good.
func (b *Budget) Refund(key string) {
	b.perKey.refund(key)
	b.all.refund("")
}
