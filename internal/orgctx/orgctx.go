// Package orgctx carries the org a request works in. The org comes from the
// session or the API token, never from anything the client sends, and a missing
// org is an error, not a default.
package orgctx

import (
	"context"

	"github.com/google/uuid"

	"github.com/drkgrntt/appkit/orgctx"
)

// ErrNoOrg means the context has no org. Callers fail the request rather than
// guess one.
var ErrNoOrg = orgctx.ErrNoOrg

// Choice is an org the signed-in user can switch to, for the page's org menu.
type Choice = orgctx.Choice

// With returns a context that works in org.
func With(ctx context.Context, org uuid.UUID) context.Context { return orgctx.With(ctx, org) }

// From returns the org, or ErrNoOrg.
func From(ctx context.Context) (uuid.UUID, error) { return orgctx.From(ctx) }

// WithChoices adds the user's orgs for the layout to show.
func WithChoices(ctx context.Context, choices []Choice) context.Context {
	return orgctx.WithChoices(ctx, choices)
}

// Choices returns the orgs to show in the menu, or none.
func Choices(ctx context.Context) []Choice { return orgctx.Choices(ctx) }

// IsOwner only decides what the page shows; RequireOwner decides what is allowed.
func IsOwner(ctx context.Context) bool { return orgctx.IsOwner(ctx) }

// WithUser adds the person acting.
func WithUser(ctx context.Context, user uuid.UUID) context.Context {
	return orgctx.WithUser(ctx, user)
}

// UserFrom returns the person working: a missing user is an error, never a default.
func UserFrom(ctx context.Context) (uuid.UUID, error) { return orgctx.UserFrom(ctx) }

// ErrNoUser means the context has no user.
var ErrNoUser = orgctx.ErrNoUser
