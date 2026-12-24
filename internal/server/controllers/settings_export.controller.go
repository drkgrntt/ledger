package controllers

import (
	"bufio"
	"context"
	"io"
	"log/slog"
	"time"

	"github.com/gofiber/fiber/v2"

	"ledger/internal/orgctx"
	"ledger/internal/reports"
	"ledger/internal/server/middleware"
	"ledger/internal/views"
)

// exportTimeout frees the database connection if a download stalls.
const exportTimeout = 10 * time.Minute

func init() {
	Register(func(app fiber.Router, d Deps) {
		// The export holds the whole org's books, its members' emails and its
		// token names, so only an owner downloads it.
		app.Use("/settings/export", middleware.RequireOwner(d))

		app.Get("/settings/export", func(c *fiber.Ctx) error {
			return Render(c, views.SettingsExport())
		})

		app.Get("/settings/export/receipts.zip", func(c *fiber.Ctx) error {
			return exportStream(c, "receipts.zip", "", func(ctx context.Context) (*reports.Stream, error) {
				return reports.OpenReceipts(ctx, d.DB)
			})
		})

		app.Get("/settings/export/tables/:table", func(c *fiber.Ctx) error {
			name := c.Params("table")
			// A CSV cut short would look complete, so say so in the file.
			return exportStream(c, name+".csv", "\nEXPORT FAILED: this file is incomplete\n",
				func(ctx context.Context) (*reports.Stream, error) {
					return reports.OpenTable(ctx, d.DB, name)
				})
		})
	})
}

// exportStream runs the query first, so its errors still get a status code, then
// streams the file.
func exportStream(c *fiber.Ctx, filename, onError string, open func(context.Context) (*reports.Stream, error)) error {
	// Not the request's context: the body is written after the handler returns.
	// It still has to say which org the file is of.
	org, err := orgctx.From(c.UserContext())
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(orgctx.With(context.Background(), org), exportTimeout)
	stream, err := open(ctx)
	if err != nil {
		cancel()
		return err
	}
	c.Attachment(filename)
	c.Context().SetBodyStreamWriter(func(w *bufio.Writer) {
		defer cancel()
		defer stream.Close()
		// The recover middleware does not reach this goroutine.
		defer func() {
			if p := recover(); p != nil {
				slog.Error("export panicked", "file", filename, "panic", p)
			}
		}()
		if err := stream.Write(w); err != nil {
			slog.Error("export failed", "file", filename, "error", err)
			_, _ = io.WriteString(w, onError)
		}
	})
	return nil
}
