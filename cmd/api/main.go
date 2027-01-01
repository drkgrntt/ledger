// Command api is the web server.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	_ "github.com/joho/godotenv/autoload"

	"ledger/internal/database"
	"ledger/internal/server"
	"ledger/internal/server/deps"
	"ledger/internal/server/jobs"
)

func main() {
	if err := run(); err != nil {
		slog.Error("server stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	port := os.Getenv("PORT")
	if port == "" {
		return errors.New("PORT is not set")
	}

	db, err := database.Open(ctx, database.ConfigFromEnv().DSN())
	if err != nil {
		return err
	}
	defer db.Close()

	// Anything but an explicit "local" gets the production settings.
	d := deps.New(db, os.Getenv("APP_ENV") != "local")
	// Write the last usage counts once the server has stopped. Runs before the
	// database closes.
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := d.Usage.Close(ctx); err != nil {
			slog.Warn("usage counts not written", "error", err)
		}
	}()
	app, err := server.New(d, os.Getenv("APP_BASE_URL"))
	if err != nil {
		return err
	}

	scheduler, err := jobs.Start(ctx, d, jobs.ScheduleLocation(ctx, d))
	if err != nil {
		return err
	}
	defer func() {
		if err := scheduler.Shutdown(); err != nil {
			slog.Error("stop scheduler", "error", err)
		}
	}()

	// Loopback only: nginx is the public face, and the rate limiter trusts the
	// X-Real-IP header it sets.
	addr := net.JoinHostPort("127.0.0.1", port)
	failed := make(chan error, 1)
	go func() { failed <- app.Listen(addr) }()
	slog.Info("listening", "addr", addr)

	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
		slog.Info("shutting down")
		err := app.ShutdownWithTimeout(10 * time.Second)
		d.Tasks.Wait() // account email still being sent
		return err
	}
}
