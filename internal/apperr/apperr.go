// Package apperr marks which errors are the user's and maps them to responses.
package apperr

import (
	"github.com/gofiber/fiber/v2"

	"github.com/drkgrntt/appkit/apperr"
)

// ErrNotFound means the record does not exist.
var ErrNotFound = apperr.ErrNotFound

// Invalid is a validation failure. msg is shown to the user.
func Invalid(msg string) error { return apperr.Invalid(msg) }

// Message returns the text of an Invalid error, for re-rendering a form.
func Message(err error) (string, bool) { return apperr.Message(err) }

// Handler is the Fiber ErrorHandler. Unexpected errors are logged and their
// text is never sent to the client.
func Handler(c *fiber.Ctx, err error) error { return apperr.Handler(c, err) }
