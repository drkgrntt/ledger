package apperr

import (
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
)

func TestHandler(t *testing.T) {
	cases := []struct {
		err    error
		status int
		body   string
	}{
		{Invalid("Name is required."), 422, "Name is required."},
		{fmt.Errorf("save: %w", Invalid("Bad.")), 422, "Bad."},
		{fmt.Errorf("load: %w", ErrNotFound), 404, "Not found."},
		{fiber.ErrMethodNotAllowed, 405, "Method Not Allowed"},
		{errors.New("password=hunter2"), 500, "Something went wrong."},
	}
	for _, c := range cases {
		app := fiber.New(fiber.Config{ErrorHandler: Handler})
		app.Get("/", func(*fiber.Ctx) error { return c.err })
		res, err := app.Test(httptest.NewRequest("GET", "/", nil))
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		if res.StatusCode != c.status || string(body) != c.body {
			t.Errorf("%v: got %d %q", c.err, res.StatusCode, body)
		}
	}
}
