package orgctx

import (
	"context"

	"github.com/google/uuid"
)

// Choice is an org the signed-in user can switch to. It is for the page's org
// menu only; the org that queries use comes from From.
type Choice struct {
	ID      uuid.UUID
	Name    string
	Role    string
	Current bool
}

type choicesKey struct{}

// WithChoices adds the user's orgs for the layout to show.
func WithChoices(ctx context.Context, choices []Choice) context.Context {
	return context.WithValue(ctx, choicesKey{}, choices)
}

// IsOwner reports whether the signed-in person owns the org they are working
// in. It only decides what the page shows; RequireOwner decides what is allowed.
func IsOwner(ctx context.Context) bool {
	for _, c := range Choices(ctx) {
		if c.Current {
			return c.Role == "owner"
		}
	}
	return false
}

// Choices returns the orgs to show in the menu, or none.
func Choices(ctx context.Context) []Choice {
	c, _ := ctx.Value(choicesKey{}).([]Choice)
	return c
}
