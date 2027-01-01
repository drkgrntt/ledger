// Package web holds the static assets, compiled into the binary.
package web

import (
	"embed"

	"github.com/drkgrntt/appkit/ui"
)

//go:embed static
var files embed.FS

// Static is the app's static files, with the shared rules from appkit's base.css
// in front of css/app.css.
var Static = ui.WithBase(files, "static/css/app.css")
