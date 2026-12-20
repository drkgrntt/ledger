package jobs

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"time"

	"github.com/go-co-op/gocron/v2"

	"ledger/internal/backup"
	"ledger/internal/database"
	"ledger/internal/mail"
)

func init() {
	Register(Job{
		Name:     "database-backup",
		Schedule: gocron.DailyJob(1, gocron.NewAtTimes(gocron.NewAtTime(3, 40, 0))),
		Run:      databaseBackup,
	})
}

// databaseBackup runs in production only. A backup that fails silently looks
// the same as one that works, so every failure is emailed to the owner.
func databaseBackup(ctx context.Context, d Deps) error {
	if os.Getenv("APP_ENV") != "production" {
		return nil
	}
	runCtx, cancel := context.WithTimeout(ctx, time.Hour)
	defer cancel()

	store, err := backup.R2FromEnv()
	if err != nil {
		err = &backup.StepError{Step: "configuration", Err: err}
	} else {
		err = backup.Run(runCtx, store, backup.PgDump(database.ConfigFromEnv()), d.Now())
	}
	if err != nil {
		alertBackupFailure(ctx, d.Mail, err)
		return err
	}
	slog.Info("database backed up")
	return nil
}

// alertBackupFailure names the failed step only; details stay in the log.
func alertBackupFailure(ctx context.Context, sender mail.Sender, cause error) {
	to := os.Getenv("OWNER_EMAIL")
	if sender == nil || to == "" {
		slog.Error("cannot email about the failed backup: set MG_DOMAIN, MG_KEY, MG_FROM and OWNER_EMAIL")
		return
	}
	step := "unknown"
	var e *backup.StepError
	if errors.As(cause, &e) {
		step = e.Step
	}
	// Still send if the server is shutting down.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	err := sender.Send(ctx, mail.Message{
		To:      to,
		Subject: "ledger backup failed",
		Text:    "The database backup failed at this step: " + step + ". The details are in the app's log.",
	})
	if err != nil {
		slog.Error("send backup failure email", "error", err)
	}
}
