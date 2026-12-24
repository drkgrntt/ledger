package jobs

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/go-co-op/gocron/v2"

	"ledger/internal/auth"
	"ledger/internal/server/deps"
	"ledger/internal/testutil"
)

// The registered prune job runs on startup and removes only expired sessions.
func TestStartPrunesSessions(t *testing.T) {
	d := deps.New(testutil.NewDB(t), false)
	ctx := context.Background()
	id, err := d.Auth.CreateUser(ctx, "a@b.co", "password123")
	if err != nil {
		t.Fatal(err)
	}
	org, err := d.Auth.CreateOrg(ctx, "Test Org")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Auth.AddMember(ctx, id, org, auth.RoleOwner); err != nil {
		t.Fatal(err)
	}
	for _, at := range []time.Time{time.Now().AddDate(0, -3, 0), time.Now()} {
		if _, err := d.Auth.CreateSession(ctx, id, org, at); err != nil {
			t.Fatal(err)
		}
	}

	s, err := Start(ctx, d, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Shutdown()

	var n int
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if err := d.DB.QueryRow(`SELECT count(*) FROM sessions`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n == 1 {
			return
		}
	}
	t.Fatalf("sessions left: %d", n)
}

func TestFailingJobsDoNotCrash(t *testing.T) {
	done := make(chan struct{}, 2)
	job := func(name string, f func() error) Job {
		return Job{Name: name, Schedule: gocron.DurationJob(time.Hour), RunOnStartup: true,
			Run: func(context.Context, Deps) error {
				defer func() { done <- struct{}{} }()
				return f()
			}}
	}
	s, err := start(context.Background(), Deps{}, time.UTC, []Job{
		job("panics", func() error { panic("boom") }),
		job("errors", func() error { return errors.New("boom") }),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Shutdown()
	for range 2 {
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("job did not run")
		}
	}
}

// Startup picks the schedule's timezone with no org in the context. It reads the
// oldest org's, and does not fail on a new install with no org at all.
func TestScheduleLocation(t *testing.T) {
	ctx := context.Background()
	db := testutil.NewDB(t)
	d := deps.New(db, true)
	if got := ScheduleLocation(ctx, d); got != time.UTC {
		t.Errorf("no org: %v, want UTC", got)
	}
	testutil.OrgContext(t, db) // the oldest org: Chicago
	if got := ScheduleLocation(ctx, d).String(); got != "America/Chicago" {
		t.Errorf("one org: %q, want America/Chicago", got)
	}
	var second string
	if err := db.QueryRow(`INSERT INTO orgs (name) VALUES ('Later') RETURNING id`).Scan(&second); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO business_settings (org_id, timezone) VALUES ($1, 'Pacific/Auckland')`, second); err != nil {
		t.Fatal(err)
	}
	if got := ScheduleLocation(ctx, d).String(); got != "America/Chicago" {
		t.Errorf("two orgs: %q, want the oldest org's America/Chicago", got)
	}
}
