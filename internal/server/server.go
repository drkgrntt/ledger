// Package server assembles the Fiber app.
package server

import (
	"io/fs"
	"net/http"
	"time"

	"github.com/drkgrntt/appkit/httpx"
	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/filesystem"
	"github.com/gofiber/fiber/v2/middleware/recover"

	"ledger/internal/apperr"
	"ledger/internal/server/controllers"
	"ledger/internal/server/deps"
	"ledger/internal/server/middleware"
	"ledger/internal/views"
	"ledger/web"
)

// New builds the app. Middleware order matters: everything is registered before
// any route, so no route can skip auth.
func New(d deps.Deps, baseURL string) (*fiber.App, error) {
	sameOrigin, err := middleware.SameOrigin(baseURL)
	if err != nil {
		return nil, err
	}
	static, err := fs.Sub(web.Static, "static")
	if err != nil {
		return nil, err
	}

	app := fiber.New(fiber.Config{
		// Without this, strings from a request are overwritten by the next one.
		Immutable:             true,
		BodyLimit:             12 * 1024 * 1024, // a 10 MB receipt plus form overhead
		ErrorHandler:          apperr.Handler,
		StrictRouting:         true,
		CaseSensitive:         true,
		ReadTimeout:           30 * time.Second,
		WriteTimeout:          60 * time.Second,
		IdleTimeout:           2 * time.Minute,
		DisableStartupMessage: true,
	})

	app.Use(recover.New(recover.Config{EnableStackTrace: true}))
	// First: a compressed body is decompressed with no size limit.
	app.Use(httpx.NoContentEncoding())
	app.Use(middleware.SecurityHeaders(d.SecureCookies))
	app.Use(sameOrigin)
	app.Use(middleware.Theme())
	app.Use(middleware.RequireAuth(d))
	// After auth: only signed-in pages are counted.
	app.Use(middleware.Usage(d.Usage))
	app.Use(middleware.BrowserZone)
	// The handler falls through on a missing file, and /static skips auth, so stop
	// there or a later catch-all route would be open.
	app.Use("/static", filesystem.New(filesystem.Config{Root: http.FS(static)}),
		func(*fiber.Ctx) error { return fiber.ErrNotFound })

	views.FeedbackOn = d.Desk != nil
	d.BaseURL = baseURL
	controllers.Mount(app, d)
	mountMCP(app, d, baseURL)
	return app, nil
}
