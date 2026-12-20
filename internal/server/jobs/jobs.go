// Package jobs holds scheduled work. Each file registers itself in init().
package jobs

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/go-co-op/gocron/v2"

	"ledger/internal/server/deps"
)

// Deps is what every job receives.
type Deps = deps.Deps

// Job is one scheduled task. It must be safe to run twice.
type Job struct {
	Name         string
	Schedule     gocron.JobDefinition
	RunOnStartup bool
	Run          func(ctx context.Context, d Deps) error
}

var registry []Job

// Register is called from init().
func Register(j Job) { registry = append(registry, j) }

// Start schedules every registered job in loc. Cancel ctx, then call Shutdown.
func Start(ctx context.Context, d Deps, loc *time.Location) (gocron.Scheduler, error) {
	return start(ctx, d, loc, registry)
}

func start(ctx context.Context, d Deps, loc *time.Location, list []Job) (gocron.Scheduler, error) {
	s, err := gocron.NewScheduler(gocron.WithLocation(loc))
	if err != nil {
		return nil, err
	}
	for _, j := range list {
		options := []gocron.JobOption{
			gocron.WithName(j.Name),
			gocron.WithSingletonMode(gocron.LimitModeReschedule),
		}
		if j.RunOnStartup {
			options = append(options, gocron.WithStartAt(gocron.WithStartImmediately()))
		}
		if _, err := s.NewJob(j.Schedule, gocron.NewTask(func() { run(ctx, d, j) }), options...); err != nil {
			_ = s.Shutdown()
			return nil, fmt.Errorf("schedule %s: %w", j.Name, err)
		}
	}
	s.Start()
	return s, nil
}

// run logs failures; a panicking job must not take the server down.
func run(ctx context.Context, d Deps, j Job) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("job panicked", "job", j.Name, "panic", r)
		}
	}()
	if err := j.Run(ctx, d); err != nil {
		slog.Error("job failed", "job", j.Name, "error", err)
	}
}
