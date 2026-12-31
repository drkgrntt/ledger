package dates

import (
	"context"
	"time"
)

type zoneKey struct{}

// WithLocation sets the zone a web request works in, taken from its browser.
func WithLocation(ctx context.Context, loc *time.Location) context.Context {
	return context.WithValue(ctx, zoneKey{}, loc)
}

// LocationOr is the request's zone, or fallback, the business's own, where
// there is none: MCP, jobs and browsers that sent nothing usable.
func LocationOr(ctx context.Context, fallback *time.Location) *time.Location {
	if loc, ok := ctx.Value(zoneKey{}).(*time.Location); ok {
		return loc
	}
	return fallback
}
