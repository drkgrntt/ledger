// Package theme reads the light or dark choice made on the Settings page.
// appkit's theme package keeps it.
package theme

import (
	"context"

	"github.com/drkgrntt/appkit/theme"
)

// From is the choice in ctx: "light", "dark", or "" for the device's setting.
func From(ctx context.Context) string { return theme.From(ctx) }
