package expenses_test

import (
	"database/sql"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"ledger/internal/apperr"
	"ledger/internal/dates"
	. "ledger/internal/expenses"
	"ledger/internal/testutil"
)

func rule(cat uuid.UUID) RuleInput {
	return RuleInput{
		Vendor: "Host", CategoryID: cat, AmountCents: 500, TaxCents: 20, Note: "plan",
		Frequency: Monthly, Interval: 1, Anchor: day("2026-01-31"),
	}
}

func spent(t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.Query(`SELECT spent_on::text FROM expenses ORDER BY spent_on`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

func generate(t *testing.T, db *sql.DB, today string) int {
	t.Helper()
	ctx := testutil.ContextOf(t, db)
	n, err := Generate(ctx, db, day(today))
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func nextOn(t *testing.T, db *sql.DB, id uuid.UUID) string {
	t.Helper()
	ctx := testutil.ContextOf(t, db)
	r, err := GetRule(ctx, db, id)
	if err != nil {
		t.Fatal(err)
	}
	return r.NextOn.String()
}

func TestOccurrence(t *testing.T) {
	for _, c := range []struct {
		anchor, freq string
		interval     int
		want         []string
	}{
		{"2026-01-31", Monthly, 1, []string{"2026-01-31", "2026-02-28", "2026-03-31", "2026-04-30", "2026-05-31"}},
		{"2028-01-29", Monthly, 1, []string{"2028-01-29", "2028-02-29", "2028-03-29"}},
		{"2025-11-30", Monthly, 3, []string{"2025-11-30", "2026-02-28", "2026-05-30", "2026-08-30"}},
		{"2028-02-29", Yearly, 1, []string{"2028-02-29", "2029-02-28", "2030-02-28", "2031-02-28", "2032-02-29"}},
		{"2026-12-28", Weekly, 2, []string{"2026-12-28", "2027-01-11", "2027-01-25"}},
	} {
		var got []string
		for n := range len(c.want) {
			got = append(got, Occurrence(day(c.anchor), c.freq, c.interval, n).String())
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s %s/%d: %v", c.anchor, c.freq, c.interval, got)
		}
	}
}

func TestRuleValidation(t *testing.T) {
	t.Parallel()
	db, cat := setup(t)
	ctx := testutil.ContextOf(t, db)
	for name, change := range map[string]func(*RuleInput){
		"frequency":      func(in *RuleInput) { in.Frequency = "daily" },
		"interval 0":     func(in *RuleInput) { in.Interval = 0 },
		"interval 101":   func(in *RuleInput) { in.Interval = 101 },
		"no start":       func(in *RuleInput) { in.Anchor = dates.Date{} },
		"old start":      func(in *RuleInput) { in.Anchor = day("1999-12-31") },
		"ends early":     func(in *RuleInput) { in.EndsOn = day("2026-01-30") },
		"zero amount":    func(in *RuleInput) { in.AmountCents = 0 },
		"tax over":       func(in *RuleInput) { in.TaxCents = 501 },
		"no vendor":      func(in *RuleInput) { in.Vendor = "" },
		"no category":    func(in *RuleInput) { in.CategoryID = uuid.New() },
		"unknown client": func(in *RuleInput) { in.ClientID = uuid.New() },
	} {
		in := rule(cat)
		change(&in)
		_, err := CreateRule(ctx, db, in)
		wantInvalid(t, name, err)
	}
	if n := count(t, db, "recurring_rules"); n != 0 {
		t.Errorf("rejected input wrote %d rules", n)
	}
	missing := uuid.New()
	for name, err := range map[string]error{
		"update": UpdateRule(ctx, db, missing, rule(cat)),
		"pause":  SetRuleActive(ctx, db, missing, false),
		"delete": DeleteRule(ctx, db, missing),
	} {
		if !errors.Is(err, apperr.ErrNotFound) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestGenerate(t *testing.T) {
	t.Parallel()
	db, cat := setup(t)
	ctx := testutil.ContextOf(t, db)
	in := rule(cat)
	in.ClientID = addClient(t, db, "Bob")
	id, err := CreateRule(ctx, db, in)
	if err != nil {
		t.Fatal(err)
	}
	if got := nextOn(t, db, id); got != "2026-01-31" {
		t.Fatalf("new rule next_on %s", got)
	}
	if n := generate(t, db, "2026-01-30"); n != 0 {
		t.Errorf("early: %d", n)
	}
	if n := generate(t, db, "2026-03-31"); n != 3 {
		t.Errorf("catch up: %d", n)
	}
	want := []string{"2026-01-31", "2026-02-28", "2026-03-31"}
	if got := spent(t, db); !slices.Equal(got, want) {
		t.Errorf("dates: %v", got)
	}
	var e struct {
		amount, tax int64
		note        string
		linked      bool
	}
	err = db.QueryRow(`SELECT amount_cents, tax_cents, note, client_id = $1 AND recurring_rule_id = $2
		AND EXISTS (SELECT 1 FROM recurring_runs r WHERE r.expense_id = expenses.id)
		FROM expenses LIMIT 1`, in.ClientID, id).Scan(&e.amount, &e.tax, &e.note, &e.linked)
	if err != nil || e.amount != 500 || e.tax != 20 || e.note != "plan" || !e.linked {
		t.Errorf("expense: %+v %v", e, err)
	}
	if got := nextOn(t, db, id); got != "2026-04-30" {
		t.Errorf("next_on %s", got)
	}
	if n := generate(t, db, "2026-03-31"); n != 0 {
		t.Errorf("second run: %d", n)
	}

	// A deleted expense stays deleted, even if next_on were wound back.
	if _, err := db.Exec(`DELETE FROM expenses WHERE spent_on = '2026-02-28'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE recurring_rules SET next_on = anchor_date`); err != nil {
		t.Fatal(err)
	}
	if n := generate(t, db, "2026-03-31"); n != 0 {
		t.Errorf("regenerated %d", n)
	}
	if got := nextOn(t, db, id); got != "2026-04-30" {
		t.Errorf("next_on after rewind %s", got)
	}

	// Deleting the rule keeps what it made.
	if err := DeleteRule(ctx, db, id); err != nil {
		t.Fatal(err)
	}
	if n := count(t, db, "expenses"); n != 2 {
		t.Errorf("expenses after rule delete: %d", n)
	}
}

func TestGenerateConcurrently(t *testing.T) {
	t.Parallel()
	db, cat := setup(t)
	ctx := testutil.ContextOf(t, db)
	in := rule(cat)
	in.Frequency, in.Anchor = Weekly, day("2026-01-01")
	if _, err := CreateRule(ctx, db, in); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	total := 0
	for range 4 {
		wg.Go(func() {
			n, err := Generate(ctx, db, day("2026-03-05"))
			if err != nil {
				t.Error(err)
			}
			mu.Lock()
			defer mu.Unlock()
			total += n
		})
	}
	wg.Wait()
	if total != 10 || count(t, db, "expenses") != 10 {
		t.Errorf("made %d, rows %d, want 10", total, count(t, db, "expenses"))
	}
}

func TestGenerateStopsAndCaps(t *testing.T) {
	t.Parallel()
	db, cat := setup(t)
	ctx := testutil.ContextOf(t, db)
	in := rule(cat)
	in.EndsOn = day("2026-02-28")
	ended, err := CreateRule(ctx, db, in)
	if err != nil {
		t.Fatal(err)
	}
	paused, err := CreateRule(ctx, db, rule(cat))
	if err != nil {
		t.Fatal(err)
	}
	if err := SetRuleActive(ctx, db, paused, false); err != nil {
		t.Fatal(err)
	}
	if n := generate(t, db, "2026-06-01"); n != 2 {
		t.Errorf("ends_on is inclusive: %d", n)
	}
	if n := generate(t, db, "2026-07-01"); n != 0 {
		t.Errorf("after end: %d (%s)", n, nextOn(t, db, ended))
	}
	// Resuming fills in what the pause skipped.
	if err := SetRuleActive(ctx, db, paused, true); err != nil {
		t.Fatal(err)
	}
	if n := generate(t, db, "2026-03-31"); n != 3 {
		t.Errorf("resume: %d", n)
	}

	long := rule(cat)
	long.Frequency, long.Anchor = Weekly, day("2000-01-01")
	if err := DeleteRule(ctx, db, paused); err != nil {
		t.Fatal(err)
	}
	if _, err := CreateRule(ctx, db, long); err != nil {
		t.Fatal(err)
	}
	if n := generate(t, db, "2026-01-01"); n != 520 {
		t.Errorf("first capped run: %d", n)
	}
	if n := generate(t, db, "2026-01-01"); n != 520 {
		t.Errorf("second run continues: %d", n)
	}
}

func TestGenerateOneFailureDoesNotStopOthers(t *testing.T) {
	t.Parallel()
	db, cat := setup(t)
	ctx := testutil.ContextOf(t, db)
	bad := rule(cat)
	bad.Note, bad.Anchor = "boom", day("2026-01-01")
	badID, err := CreateRule(ctx, db, bad)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := CreateRule(ctx, db, rule(cat)); err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`
		CREATE FUNCTION boom() RETURNS trigger LANGUAGE plpgsql AS
		$$ BEGIN IF NEW.note = 'boom' THEN RAISE 'boom'; END IF; RETURN NEW; END $$;
		CREATE TRIGGER boom BEFORE INSERT ON expenses FOR EACH ROW EXECUTE FUNCTION boom()`)
	if err != nil {
		t.Fatal(err)
	}
	n, err := Generate(ctx, db, day("2026-01-31"))
	if n != 1 || err == nil || !strings.Contains(err.Error(), badID.String()) {
		t.Errorf("n=%d err=%v", n, err)
	}
	// The failed date left no run behind, so it is retried.
	if count(t, db, "recurring_runs") != 1 || nextOn(t, db, badID) != "2026-01-01" {
		t.Errorf("failed rule was advanced to %s", nextOn(t, db, badID))
	}
}

func TestUpdateRuleSchedule(t *testing.T) {
	t.Parallel()
	db, cat := setup(t)
	ctx := testutil.ContextOf(t, db)
	id, err := CreateRule(ctx, db, rule(cat))
	if err != nil {
		t.Fatal(err)
	}
	generate(t, db, "2026-03-31") // next_on 2026-04-30

	in := rule(cat)
	in.AmountCents, in.TaxCents, in.Vendor = 900, 0, "New Host"
	update := func() {
		t.Helper()
		if err := UpdateRule(ctx, db, id, in); err != nil {
			t.Fatal(err)
		}
	}
	update()
	if got := nextOn(t, db, id); got != "2026-04-30" {
		t.Errorf("unchanged schedule moved to %s", got)
	}
	var old int
	if err := db.QueryRow(`SELECT count(*) FROM expenses e JOIN vendors v ON v.id = e.vendor_id
		WHERE e.amount_cents = 500 AND v.name = 'Host'`).Scan(&old); err != nil || old != 3 {
		t.Errorf("past expenses changed: %d %v", old, err)
	}

	in.Anchor = day("2026-01-15")
	update()
	if got := nextOn(t, db, id); got != "2026-05-15" {
		t.Errorf("new anchor: %s", got)
	}
	in.Anchor = day("2026-08-01")
	update()
	if got := nextOn(t, db, id); got != "2026-08-01" {
		t.Errorf("later anchor: %s", got)
	}

	// Never a date that already has a run.
	if _, err := db.Exec(`UPDATE recurring_rules SET next_on = '2026-02-01' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	in.Anchor = day("2026-02-28") // already generated
	update()
	if got := nextOn(t, db, id); got != "2026-03-28" {
		t.Errorf("skip run date: %s", got)
	}
}

// A start date typed with the wrong year must be correctable.
func TestUpdateRuleCorrectsStartDate(t *testing.T) {
	t.Parallel()
	db, cat := setup(t)
	ctx := testutil.ContextOf(t, db)
	in := rule(cat)
	in.Anchor = day("2027-12-01")
	id, err := CreateRule(ctx, db, in)
	if err != nil {
		t.Fatal(err)
	}
	in.Anchor = day("2026-12-01")
	if err := UpdateRule(ctx, db, id, in); err != nil {
		t.Fatal(err)
	}
	if got := nextOn(t, db, id); got != "2026-12-01" {
		t.Errorf("never-run rule: next %s", got)
	}

	// After it has run, a later start date is charged on that date.
	generate(t, db, "2026-12-19") // next_on 2027-01-01
	in.Anchor = day("2026-12-20")
	if err := UpdateRule(ctx, db, id, in); err != nil {
		t.Fatal(err)
	}
	if got := nextOn(t, db, id); got != "2026-12-20" {
		t.Errorf("new start after last charge: next %s", got)
	}
}
