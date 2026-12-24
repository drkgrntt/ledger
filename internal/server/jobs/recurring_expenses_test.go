package jobs

import (
	"context"
	"testing"
	"time"

	"ledger/internal/server/deps"
	"ledger/internal/testutil"
)

// "Today" is the business's day, not the server's.
func TestRecurringExpensesUsesBusinessDate(t *testing.T) {
	ctx := context.Background()
	db := testutil.NewDB(t)
	testutil.OrgContext(t, db) // the one org, which the job finds itself
	d := deps.New(db, true)
	// 03:00 UTC on the 2nd is still the 1st in Chicago.
	d.Now = func() time.Time { return time.Date(2026, 3, 2, 3, 0, 0, 0, time.UTC) }
	if _, err := db.Exec(`INSERT INTO recurring_rules (amount_cents, frequency, anchor_date, next_on)
		VALUES (100, 'weekly', '2026-03-01', '2026-03-01'), (100, 'weekly', '2026-03-02', '2026-03-02')`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := recurringExpenses(ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM expenses`).Scan(&n); err != nil || n != 1 {
		t.Errorf("expenses: %d %v", n, err)
	}
}

// Every org gets its own run, on its own business date (tenancy rule 9).
func TestRecurringExpensesRunsForEveryOrg(t *testing.T) {
	ctx := context.Background()
	db := testutil.NewDB(t)
	testutil.OrgContext(t, db) // org A: Chicago
	d := deps.New(db, true)
	// 03:00 UTC on the 2nd is the 1st in Chicago and the 2nd in Auckland.
	d.Now = func() time.Time { return time.Date(2026, 3, 2, 3, 0, 0, 0, time.UTC) }
	var b string
	if err := db.QueryRow(`INSERT INTO orgs (name) VALUES ('Auckland Org') RETURNING id`).Scan(&b); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO business_settings (org_id, timezone) VALUES ($1, 'Pacific/Auckland')`, b); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO recurring_rules (amount_cents, frequency, anchor_date, next_on) VALUES (100, 'weekly', '2026-03-02', '2026-03-02')`); err != nil {
		t.Fatal(err) // org A: not due yet on its date
	}
	if _, err := db.Exec(`INSERT INTO recurring_rules (org_id, amount_cents, frequency, anchor_date, next_on) VALUES ($1, 100, 'weekly', '2026-03-02', '2026-03-02')`, b); err != nil {
		t.Fatal(err)
	}
	if err := recurringExpenses(ctx, d); err != nil {
		t.Fatal(err)
	}
	var inB, inA int
	if err := db.QueryRow(`SELECT count(*) FILTER (WHERE org_id = $1), count(*) FILTER (WHERE org_id <> $1) FROM expenses`, b).Scan(&inB, &inA); err != nil {
		t.Fatal(err)
	}
	if inB != 1 || inA != 0 {
		t.Errorf("expenses: %d in the Auckland org, %d in the Chicago org; want 1 and 0", inB, inA)
	}
}
