// Package web holds the static assets, compiled into the binary.
package web

import "embed"

//go:embed static
var Static embed.FS
