// Package apperr marks which errors are the user's and maps them to responses.
package apperr

import (
	"errors"
	"log/slog"

	"github.com/gofiber/fiber/v2"
)

// ErrNotFound means the record does not exist.
var ErrNotFound = errors.New("not found")

type invalid struct{ msg string }

func (e *invalid) Error() string { return e.msg }

// Invalid is a validation failure. msg is shown to the user.
func Invalid(msg string) error { return &invalid{msg} }

// Message returns the text of an Invalid error, for re-rendering a form.
func Message(err error) (string, bool) {
	var e *invalid
	if errors.As(err, &e) {
		return e.msg, true
	}
	return "", false
}

// Handler is the Fiber ErrorHandler. Unexpected errors are logged and their
// text is never sent to the client.
func Handler(c *fiber.Ctx, err error) error {
	status, msg := fiber.StatusInternalServerError, "Something went wrong."

	var fe *fiber.Error
	if m, ok := Message(err); ok {
		status, msg = fiber.StatusUnprocessableEntity, m
	} else if errors.Is(err, ErrNotFound) {
		status, msg = fiber.StatusNotFound, "Not found."
	} else if errors.As(err, &fe) && fe.Code < 500 {
		// Fiber's own 404, 405, 413 and the like.
		status, msg = fe.Code, fe.Message
	} else {
		slog.Error("request failed", "method", c.Method(), "path", c.Path(), "error", err)
	}

	c.Set(fiber.HeaderContentType, fiber.MIMETextPlainCharsetUTF8)
	return c.Status(status).SendString(msg)
}
