package jobs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/go-co-op/gocron/v2"

	"ledger/internal/dates"
	"ledger/internal/expenses"
	"ledger/internal/orgctx"
)

func init() {
	Register(Job{
		Name:         "recurring-expenses",
		Schedule:     gocron.DailyJob(1, gocron.NewAtTimes(gocron.NewAtTime(0, 10, 0))),
		RunOnStartup: true,
		Run:          recurringExpenses,
	})
}

// recurringExpenses works inside each org with that org's own timezone, so a
// failing org does not stop the others (tenancy rule 9).
func recurringExpenses(ctx context.Context, d Deps) error {
	orgs, err := d.Auth.OrgIDs(ctx)
	if err != nil {
		return err
	}
	var failures []error
	for _, org := range orgs {
		octx := orgctx.With(ctx, org)
		loc, err := d.Settings.Location(octx)
		if err != nil {
			failures = append(failures, fmt.Errorf("org %s: %w", org, err))
			continue
		}
		n, err := expenses.Generate(octx, d.DB, dates.Today(d.Now(), loc))
		if n > 0 {
			slog.Info("recurring expenses created", "org", org, "count", n)
		}
		if err != nil {
			failures = append(failures, fmt.Errorf("org %s: %w", org, err))
		}
	}
	return errors.Join(failures...)
}
