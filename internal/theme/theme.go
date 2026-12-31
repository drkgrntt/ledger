// Package theme carries the light or dark choice made on the Settings page.
package theme

import "context"

// Cookie holds the choice. Without it the device's setting applies.
const Cookie = "theme"

type key struct{}

// Parse returns "light", "dark", or "" for anything else.
func Parse(v string) string {
	if v == "light" || v == "dark" {
		return v
	}
	return ""
}

// With adds the choice to ctx for the views.
func With(ctx context.Context, v string) context.Context {
	return context.WithValue(ctx, key{}, Parse(v))
}

// From is the choice in ctx, or "".
func From(ctx context.Context) string {
	v, _ := ctx.Value(key{}).(string)
	return v
}
