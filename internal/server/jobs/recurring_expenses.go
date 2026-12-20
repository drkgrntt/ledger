package jobs

import (
	"context"
	"log/slog"

	"github.com/go-co-op/gocron/v2"

	"ledger/internal/dates"
	"ledger/internal/expenses"
)

func init() {
	Register(Job{
		Name:         "recurring-expenses",
		Schedule:     gocron.DailyJob(1, gocron.NewAtTimes(gocron.NewAtTime(0, 10, 0))),
		RunOnStartup: true,
		Run:          recurringExpenses,
	})
}

func recurringExpenses(ctx context.Context, d Deps) error {
	loc, err := d.Settings.Location(ctx)
	if err != nil {
		return err
	}
	n, err := expenses.Generate(ctx, d.DB, dates.Today(d.Now(), loc))
	if n > 0 {
		slog.Info("recurring expenses created", "count", n)
	}
	return err
}
