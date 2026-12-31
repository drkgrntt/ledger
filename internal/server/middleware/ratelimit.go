package middleware

import (
	"net/netip"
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
		if !l.allow(ClientKey(c), now()) {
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

// ClientKey identifies the visitor for rate limiting. Production traffic arrives
// through the Cloudflare tunnel, which sets CF-Connecting-IP and overwrites any
// value the visitor sent; the server only listens on loopback, so nothing else
// can reach it. X-Real-IP (set by nginx) is the fallback for local runs and
// for any host still behind nginx. The socket address alone would always be the
// proxy's.
func ClientKey(c *fiber.Ctx) string {
	ip := ""
	if a, err := netip.ParseAddr(strings.TrimSpace(c.Get("CF-Connecting-IP"))); err == nil {
		ip = a.String()
	}
	if ip == "" {
		ip = strings.TrimSpace(c.Get("X-Real-IP"))
	}
	if ip == "" {
		ip = c.IP()
	}
	// One IPv6 customer holds a whole /64, so count the block, not the address.
	if a, err := netip.ParseAddr(ip); err == nil && a.Is6() && !a.Is4In6() {
		if block, err := a.WithZone("").Prefix(64); err == nil {
			return block.String()
		}
	}
	return ip
}

// refund takes back one hit counted by allow.
func (l *windowLimiter) refund(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if h := l.hits[key]; h != nil && h.count > 0 {
		h.count--
	}
}

// Budget caps failed attempts two ways. Per (client, account): a person who
// keeps failing is stopped, but only for their own address, so someone who knows
// an account's email cannot lock the real owner out from elsewhere. Per account
// across all addresses, a higher cap that stops guessing spread over many
// addresses. There is no cap across all accounts: it would let one attacker
// block every login.
type Budget struct {
	perPair, perKey windowLimiter
	now             func() time.Time
}

func NewBudget(perPair, perKey int, window time.Duration, now func() time.Time) *Budget {
	return &Budget{
		perPair: windowLimiter{max: perPair, window: window, hits: map[string]*hitWindow{}},
		perKey:  windowLimiter{max: perKey, window: window, hits: map[string]*hitWindow{}},
		now:     now,
	}
}

// Take counts an attempt before it is made, so a burst can't slip past the cap.
// It reports false when this client or the account has none left. A client that
// is already refused doesn't use up the account's allowance.
func (b *Budget) Take(client, key string) bool {
	now := b.now()
	return b.perPair.allow(client+"|"+key, now) && b.perKey.allow(key, now)
}

// Refund returns an attempt that turned out to be good.
func (b *Budget) Refund(client, key string) {
	b.perPair.refund(client + "|" + key)
	b.perKey.refund(key)
}
