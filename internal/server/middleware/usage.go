package middleware

import (
	"context"

	"github.com/drkgrntt/appkit/usage"
	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"

	"ledger/internal/demo"
)

// counted leaves the demo out: it is shared, so its numbers say nothing.
func counted(w usage.Who) bool { return w.Org != demo.OrgID && w.User != demo.UserID }

// Usage counts the pages served to signed-in people.
func Usage(r *usage.Recorder) fiber.Handler {
	return r.Middleware(func(c *fiber.Ctx) (usage.Who, bool) {
		who := usage.Who{Org: OrgID(c), User: UserID(c)}
		return who, who.User != uuid.Nil && counted(who)
	})
}

// UsageContext lets an MCP request's tool calls be counted and read. user is
// uuid.Nil for a token with no known maker.
func UsageContext(ctx context.Context, r *usage.Recorder, org, user uuid.UUID) context.Context {
	who := usage.Who{Org: org, User: user}
	if !counted(who) {
		return ctx
	}
	return r.Context(ctx, who)
}
