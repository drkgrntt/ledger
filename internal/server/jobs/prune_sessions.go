package jobs

import (
	"context"

	"github.com/go-co-op/gocron/v2"
)

func init() {
	Register(Job{
		Name:         "prune-sessions",
		Schedule:     gocron.DailyJob(1, gocron.NewAtTimes(gocron.NewAtTime(3, 15, 0))),
		RunOnStartup: true,
		Run: func(ctx context.Context, d Deps) error {
			_, err := d.Auth.PruneSessions(ctx, d.Now())
			return err
		},
	})
}
