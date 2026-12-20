// Package controllers holds the HTTP handlers. Each file registers itself in
// init(), so adding one edits no shared file.
package controllers

import (
	"github.com/a-h/templ"
	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"

	"ledger/internal/apperr"
	"ledger/internal/server/deps"
)

// Deps is what every controller receives.
type Deps = deps.Deps

// Controller adds its routes to the app. All routes require a session.
type Controller func(app fiber.Router, d Deps)

var registry []Controller

// Register is called from init().
func Register(c Controller) { registry = append(registry, c) }

// Mount adds every registered controller's routes.
func Mount(app fiber.Router, d Deps) {
	for _, c := range registry {
		c(app, d)
	}
}

// Render writes a templ component as HTML. Set any non-200 status first.
func Render(c *fiber.Ctx, view templ.Component) error {
	c.Set(fiber.HeaderContentType, fiber.MIMETextHTMLCharsetUTF8)
	return view.Render(c.UserContext(), c.Response().BodyWriter())
}

// ParamID reads a UUID route parameter. A malformed one is a 404, not a
// database error.
func ParamID(c *fiber.Ctx, name string) (uuid.UUID, error) {
	id, err := uuid.Parse(c.Params(name))
	if err != nil {
		return uuid.Nil, apperr.ErrNotFound
	}
	return id, nil
}
