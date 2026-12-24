package timetracking_test

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"ledger/internal/apperr"
	"ledger/internal/clients"
	"ledger/internal/dates"
	"ledger/internal/orgctx"
	"ledger/internal/testutil"
	tt "ledger/internal/timetracking"
)

func TestParseDuration(t *testing.T) {
	good := map[string]int64{
		"1.5": 5400, " 2 ": 7200, ".5": 1800, "0.25": 900, "0": 0, "24": 86400, "1.3333": 4800,
		"1:30": 5400, "0:05": 300, "1:30:15": 5415, "24:00": 86400, "90m": 5400, "90M": 5400, "1440m": 86400,
	}
	for in, want := range good {
		if got, err := tt.ParseDuration(in); err != nil || got != want {
			t.Errorf("%q = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{
		"", " ", ".", "abc", "-1", "-0:30", "-5m", "1:60", "1:5", "1:", ":30", "1.", "1,5", "1e3", "m", "1.5m",
		"25", "24.001", "24:01", "1441m", "999999999999999999999", "1h30", "NaN",
	} {
		if got, err := tt.ParseDuration(in); err == nil {
			t.Errorf("%q accepted as %d", in, got)
		} else if _, ok := apperr.Message(err); !ok {
			t.Errorf("%q: not a user error: %v", in, err)
		}
	}
	for secs, want := range map[int64]string{0: "0:00", 5400: "1:30", 5415: "1:30:15", 360000: "100:00"} {
		if got := tt.FormatDuration(secs); got != want {
			t.Errorf("format %d = %q", secs, got)
		}
	}
}

type fixture struct {
	db             *sql.DB
	ctx            context.Context
	client, other  uuid.UUID
	project, rated uuid.UUID // of client: without and with its own rate
	foreign        uuid.UUID // of other
}

func setup(t *testing.T) fixture {
	t.Helper()
	t.Parallel()
	f := fixture{db: testutil.NewDB(t)}
	f.ctx = testutil.OrgContext(t, f.db)
	client := func(name string, rate int64) uuid.UUID {
		c, err := clients.Create(f.ctx, f.db, clients.Input{Name: name, DefaultRateCents: rate})
		if err != nil {
			t.Fatal(err)
		}
		return c.ID
	}
	project := func(c uuid.UUID, rate *int64) uuid.UUID {
		id, err := clients.CreateProject(f.ctx, f.db, clients.ProjectInput{ClientID: c, Name: "p", RateCents: rate})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	rate := int64(20000)
	f.client, f.other = client("Acme", 10000), client("Other", 5000)
	f.project, f.rated, f.foreign = project(f.client, nil), project(f.client, &rate), project(f.other, nil)
	return f
}

func (f fixture) entry() tt.EntryInput {
	return tt.EntryInput{ClientID: f.client, WorkDate: dates.New(2026, 3, 10), DurationSeconds: 3600, Billable: true}
}

func (f fixture) add(t *testing.T, in tt.EntryInput) uuid.UUID {
	t.Helper()
	id, err := tt.Create(f.ctx, f.db, in)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (f fixture) get(t *testing.T, id uuid.UUID) tt.Entry {
	t.Helper()
	e, err := tt.Get(f.ctx, f.db, id)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// invoiceLine makes a line to lock entries with.
func (f fixture) invoiceLine(t *testing.T) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	err := f.db.QueryRow(`
		WITH i AS (INSERT INTO invoices (client_id, number, issued_on, due_on)
		           VALUES ($1, gen_random_uuid()::text, now(), now()) RETURNING id)
		INSERT INTO invoice_lines (invoice_id, unit_cents, amount_cents) SELECT id, 1, 1 FROM i RETURNING id`,
		f.client).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func invalid(t *testing.T, what string, err error, contains string) {
	t.Helper()
	if msg, ok := apperr.Message(err); !ok || !strings.Contains(msg, contains) {
		t.Errorf("%s: want validation error %q, got %v", what, contains, err)
	}
}

func notFound(t *testing.T, what string, err error) {
	t.Helper()
	if !errors.Is(err, apperr.ErrNotFound) {
		t.Errorf("%s: want not found, got %v", what, err)
	}
}

func TestCreateUpdateDelete(t *testing.T) {
	f := setup(t)
	bad := func(what, contains string, change func(*tt.EntryInput)) {
		in := f.entry()
		change(&in)
		_, err := tt.Create(f.ctx, f.db, in)
		invalid(t, what, err, contains)
	}
	bad("no client", "client", func(in *tt.EntryInput) { in.ClientID = uuid.Nil })
	bad("no date", "date", func(in *tt.EntryInput) { in.WorkDate = dates.Date{} })
	bad("negative", "24", func(in *tt.EntryInput) { in.DurationSeconds = -1 })
	bad("too long", "24", func(in *tt.EntryInput) { in.DurationSeconds = 86401 })
	bad("long note", "long", func(in *tt.EntryInput) { in.Note = strings.Repeat("x", 2001) })
	bad("foreign project", "different client", func(in *tt.EntryInput) { in.ProjectID = f.foreign })
	for what, change := range map[string]func(*tt.EntryInput){
		"unknown client":  func(in *tt.EntryInput) { in.ClientID = uuid.New() },
		"unknown project": func(in *tt.EntryInput) { in.ProjectID = uuid.New() },
	} {
		in := f.entry()
		change(&in)
		_, err := tt.Create(f.ctx, f.db, in)
		notFound(t, what, err)
	}

	id := f.add(t, f.entry())
	in := f.entry()
	in.ProjectID, in.Note, in.Billable, in.DurationSeconds = f.rated, " hi ", false, 60
	if err := tt.Update(f.ctx, f.db, id, in); err != nil {
		t.Fatal(err)
	}
	if e := f.get(t, id); e.ProjectID != f.rated || e.Note != "hi" || e.Billable || e.DurationSeconds != 60 || e.WorkDate != in.WorkDate {
		t.Errorf("updated: %+v", e)
	}
	in.ProjectID = f.foreign
	invalid(t, "update foreign project", tt.Update(f.ctx, f.db, id, in), "different client")

	if err := tt.Delete(f.ctx, f.db, id); err != nil {
		t.Fatal(err)
	}
	notFound(t, "delete again", tt.Delete(f.ctx, f.db, id))
	notFound(t, "update deleted", tt.Update(f.ctx, f.db, id, f.entry()))
}

func TestEffectiveRate(t *testing.T) {
	f := setup(t)
	for _, c := range []struct {
		project uuid.UUID
		want    int64
	}{{uuid.Nil, 10000}, {f.project, 10000}, {f.rated, 20000}} {
		in := f.entry()
		in.ProjectID = c.project
		if got := f.get(t, f.add(t, in)).RateCents; got != c.want {
			t.Errorf("project %v: rate %d, want %d", c.project, got, c.want)
		}
	}
}

func TestArchivedRefs(t *testing.T) {
	f := setup(t)
	in := f.entry()
	in.ProjectID = f.project
	id := f.add(t, in)
	if err := clients.ArchiveProject(f.ctx, f.db, f.project); err != nil {
		t.Fatal(err)
	}
	_, err := tt.Create(f.ctx, f.db, in)
	invalid(t, "archived project", err, "archived")
	if err := clients.Archive(f.ctx, f.db, f.client); err != nil {
		t.Fatal(err)
	}
	_, err = tt.Create(f.ctx, f.db, f.entry())
	invalid(t, "archived client", err, "archived")
	_, err = tt.Start(f.ctx, f.db, tt.StartInput{ClientID: f.client}, time.Now(), time.UTC)
	invalid(t, "start archived", err, "archived")
	// History keeps working.
	in.Note = "still editable"
	if err := tt.Update(f.ctx, f.db, id, in); err != nil {
		t.Errorf("edit history: %v", err)
	}
}

func TestInvoicedIsLocked(t *testing.T) {
	f := setup(t)
	id := f.add(t, f.entry())
	if _, err := f.db.Exec(`UPDATE time_entries SET invoice_line_id = $1 WHERE id = $2`, f.invoiceLine(t), id); err != nil {
		t.Fatal(err)
	}
	invalid(t, "update", tt.Update(f.ctx, f.db, id, f.entry()), "invoice")
	invalid(t, "delete", tt.Delete(f.ctx, f.db, id), "invoice")
	invalid(t, "discard", tt.Discard(f.ctx, f.db, id), "no longer running")
	if !f.get(t, id).Locked() {
		t.Error("entry should be locked")
	}
}

// An invoice that has taken the row but not committed must still win.
func TestLockUnderConcurrentInvoicing(t *testing.T) {
	f := setup(t)
	for name, change := range map[string]func(uuid.UUID) error{
		"update": func(id uuid.UUID) error {
			in := f.entry()
			in.DurationSeconds = 1
			return tt.Update(f.ctx, f.db, id, in)
		},
		"delete": func(id uuid.UUID) error { return tt.Delete(f.ctx, f.db, id) },
	} {
		id, line := f.add(t, f.entry()), f.invoiceLine(t)
		tx, err := f.db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(`UPDATE time_entries SET invoice_line_id = $1 WHERE id = $2`, line, id); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- change(id) }()
		// Wait until the change is queued behind the invoice's row lock.
		for waiting, start := 0, time.Now(); waiting == 0; time.Sleep(5 * time.Millisecond) {
			if err := f.db.QueryRow(`SELECT count(*) FROM pg_stat_activity
				WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting); err != nil {
				t.Fatal(err)
			}
			if time.Since(start) > 10*time.Second {
				t.Fatal(name + ": never blocked")
			}
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		invalid(t, name, <-done, "invoice")
		if e := f.get(t, id); e.DurationSeconds != 3600 || !e.Locked() {
			t.Errorf("%s: entry changed: %+v", name, e)
		}
	}
}

func TestTimer(t *testing.T) {
	f := setup(t)
	chicago, err := time.LoadLocation("America/Chicago")
	if err != nil {
		t.Fatal(err)
	}
	// 03:00 UTC on the 11th is still the 10th in Chicago.
	now := time.Date(2026, 3, 11, 3, 0, 0, 0, time.UTC)

	if e, err := tt.Running(f.ctx, f.db); e != nil || err != nil {
		t.Fatalf("idle: %v %v", e, err)
	}
	_, err = tt.Start(f.ctx, f.db, tt.StartInput{ClientID: f.client, ProjectID: f.foreign}, now, chicago)
	invalid(t, "foreign project", err, "different client")

	first, err := tt.Start(f.ctx, f.db, tt.StartInput{ClientID: f.client, ProjectID: f.rated, Note: "a"}, now, chicago)
	if err != nil {
		t.Fatal(err)
	}
	e := f.get(t, first)
	if !e.Running() || e.WorkDate != dates.New(2026, 3, 10) || !e.Billable || e.Elapsed(now.Add(time.Minute)) != 60 {
		t.Errorf("started: %+v", e)
	}
	invalid(t, "edit running", tt.Update(f.ctx, f.db, first, f.entry()), "running")
	invalid(t, "delete running", tt.Delete(f.ctx, f.db, first), "running")

	// A rejected start must leave the running timer alone.
	_, err = tt.Start(f.ctx, f.db, tt.StartInput{ClientID: uuid.New()}, now.Add(time.Hour), chicago)
	notFound(t, "start unknown client", err)
	if !f.get(t, first).Running() {
		t.Error("failed start stopped the timer")
	}

	second, err := tt.Start(f.ctx, f.db, tt.StartInput{ClientID: f.other}, now.Add(90*time.Second), chicago)
	if err != nil {
		t.Fatal(err)
	}
	if e := f.get(t, first); e.Running() || e.DurationSeconds != 90 {
		t.Errorf("auto stop: %+v", e)
	}
	invalid(t, "stale stop", tt.Stop(f.ctx, f.db, first, now), "no longer running")
	invalid(t, "stale discard", tt.Discard(f.ctx, f.db, first), "no longer running")

	// Over 24h stays as measured; elapsed adds to what was there.
	if _, err := f.db.Exec(`UPDATE time_entries SET duration_seconds = 10 WHERE id = $1`, second); err != nil {
		t.Fatal(err)
	}
	if err := tt.Stop(f.ctx, f.db, second, now.Add(90*time.Second+30*time.Hour+900*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if e := f.get(t, second); e.Running() || e.DurationSeconds != 30*3600+10 {
		t.Errorf("long timer: %+v", e)
	}

	third, err := tt.Start(f.ctx, f.db, tt.StartInput{ClientID: f.client}, now, chicago)
	if err != nil {
		t.Fatal(err)
	}
	if err := tt.Discard(f.ctx, f.db, third); err != nil {
		t.Fatal(err)
	}
	_, err = tt.Get(f.ctx, f.db, third)
	notFound(t, "discarded", err)
	notFound(t, "stop unknown", tt.Stop(f.ctx, f.db, uuid.New(), now))
	notFound(t, "discard unknown", tt.Discard(f.ctx, f.db, uuid.New()))
}

func TestConcurrentStarts(t *testing.T) {
	f := setup(t)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if _, err := tt.Start(f.ctx, f.db, tt.StartInput{ClientID: f.client}, time.Now(), time.UTC); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	var total, running int
	if err := f.db.QueryRow(`SELECT count(*), count(started_at) FROM time_entries`).Scan(&total, &running); err != nil {
		t.Fatal(err)
	}
	if total != 8 || running != 1 {
		t.Errorf("total %d, running %d", total, running)
	}
}

func TestListAndTotals(t *testing.T) {
	f := setup(t)
	march := tt.Filter{From: dates.New(2026, 3, 1), To: dates.New(2026, 3, 31)}
	add := func(change func(*tt.EntryInput)) uuid.UUID {
		in := f.entry()
		change(&in)
		return f.add(t, in)
	}
	add(func(in *tt.EntryInput) { in.WorkDate = march.From })                         // 1h at 100.00
	add(func(in *tt.EntryInput) { in.ProjectID, in.DurationSeconds = f.rated, 1800 }) // 0.5h at 200.00
	add(func(in *tt.EntryInput) { in.Billable, in.WorkDate = false, march.To })       // not billable
	billed := add(func(in *tt.EntryInput) {})                                         // invoiced
	add(func(in *tt.EntryInput) { in.ClientID, in.DurationSeconds = f.other, 1 })     // 1s at 50.00 rounds to 1c
	add(func(in *tt.EntryInput) { in.WorkDate = dates.New(2026, 2, 28) })             // outside
	add(func(in *tt.EntryInput) { in.WorkDate = dates.New(2026, 4, 1) })              // outside
	if _, err := f.db.Exec(`UPDATE time_entries SET invoice_line_id = $1 WHERE id = $2`, f.invoiceLine(t), billed); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(`INSERT INTO time_entries (client_id, work_date, started_at, duration_seconds)
		VALUES ($1, '2026-03-15', now(), 500)`, f.client); err != nil {
		t.Fatal(err)
	}

	list, more, err := tt.List(f.ctx, f.db, march)
	if err != nil || more || len(list) != 6 || list[0].WorkDate != march.To {
		t.Fatalf("list: %d %v %v", len(list), more, err)
	}
	sum, err := tt.Sum(f.ctx, f.db, march)
	if want := (tt.Totals{Seconds: 3*3600 + 1801, BillableSeconds: 2*3600 + 1801, UnbilledCents: 20001}); err != nil || sum != want {
		t.Errorf("sum: %+v %v, want %+v", sum, err, want)
	}

	one := march
	one.ClientID = f.other
	list, _, _ = tt.List(f.ctx, f.db, one)
	sum, _ = tt.Sum(f.ctx, f.db, one)
	if len(list) != 1 || sum.Seconds != 1 || sum.UnbilledCents != 1 {
		t.Errorf("by client: %d %+v", len(list), sum)
	}

	if _, err := f.db.Exec(`INSERT INTO time_entries (client_id, work_date)
		SELECT $1, '2026-05-01' FROM generate_series(1, $2)`, f.client, tt.PageSize+1); err != nil {
		t.Fatal(err)
	}
	may := tt.Filter{From: dates.New(2026, 5, 1), To: dates.New(2026, 5, 1)}
	list, more, _ = tt.List(f.ctx, f.db, may)
	if len(list) != tt.PageSize || !more {
		t.Errorf("page 1: %d %v", len(list), more)
	}
	may.Page = 2
	if list, more, _ = tt.List(f.ctx, f.db, may); len(list) != 1 || more {
		t.Errorf("page 2: %d %v", len(list), more)
	}

	for _, bad := range []tt.Filter{{}, {From: march.To, To: march.From}} {
		_, _, err := tt.List(f.ctx, f.db, bad)
		invalid(t, "list", err, "date")
		_, err = tt.Sum(f.ctx, f.db, bad)
		invalid(t, "sum", err, "date")
	}
}

// The running timer is each person's own: two people in one org can each have
// one, and neither can stop or discard the other's.
func TestTimerIsPerUser(t *testing.T) {
	f := setup(t)
	now := time.Date(2026, 3, 11, 15, 0, 0, 0, time.UTC)
	org, err := orgctx.From(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	var other uuid.UUID
	if err := f.db.QueryRow(`INSERT INTO users (email, password_hash) VALUES ('second@test.co', 'x') RETURNING id`).Scan(&other); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(`INSERT INTO memberships (user_id, org_id, role) VALUES ($1, $2, 'member')`, other, org); err != nil {
		t.Fatal(err)
	}
	mine, theirs := f.ctx, orgctx.WithUser(f.ctx, other)

	first, err := tt.Start(mine, f.db, tt.StartInput{ClientID: f.client}, now, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	if e, err := tt.Running(theirs, f.db); e != nil || err != nil {
		t.Fatalf("the other person sees my timer: %v %v", e, err)
	}
	second, err := tt.Start(theirs, f.db, tt.StartInput{ClientID: f.client}, now, time.UTC)
	if err != nil {
		t.Fatalf("a second person cannot start their own timer: %v", err)
	}
	if e, _ := tt.Running(mine, f.db); e == nil || e.ID != first {
		t.Errorf("my timer is %v, want %v", e, first)
	}
	if e, _ := tt.Running(theirs, f.db); e == nil || e.ID != second {
		t.Errorf("their timer is %v, want %v", e, second)
	}

	invalid(t, "stop theirs", tt.Stop(mine, f.db, second, now.Add(time.Hour)), "no longer running")
	invalid(t, "discard theirs", tt.Discard(mine, f.db, second), "no longer running")
	if e, _ := tt.Running(theirs, f.db); e == nil || e.ID != second {
		t.Error("their timer was stopped by someone else")
	}
	if err := tt.Stop(mine, f.db, first, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if e, _ := tt.Running(theirs, f.db); e == nil {
		t.Error("stopping my timer stopped theirs")
	}
}
