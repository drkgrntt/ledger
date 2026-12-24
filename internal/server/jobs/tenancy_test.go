package jobs

import (
	"context"
	"testing"
	"time"

	"ledger/internal/server/deps"
	"ledger/internal/testutil"
)

// Rule 9: a job loops over orgs and works inside each one. Each org's "today"
// is its own business day, and a charge lands in the org of its rule.
func TestRecurringExpensesWorkPerOrgInTheOrgsOwnTimezone(t *testing.T) {
	ctx := context.Background()
	db := testutil.NewDB(t)
	d := deps.New(db, true)
	// 03:00 UTC on the 2nd is still the 1st in Chicago and already the 2nd in
	// Auckland.
	d.Now = func() time.Time { return time.Date(2026, 3, 2, 3, 0, 0, 0, time.UTC) }

	var chicago, auckland string
	for name, zone := range map[string]string{"Chicago Org": "America/Chicago", "Auckland Org": "Pacific/Auckland"} {
		var org string
		if err := db.QueryRow(`INSERT INTO orgs (name) VALUES ($1) RETURNING id`, name).Scan(&org); err != nil {
			t.Fatal(err)
		}
		if name == "Chicago Org" {
			chicago = org
		} else {
			auckland = org
		}
		if _, err := db.Exec(`DELETE FROM business_settings WHERE org_id = $1`, org); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO business_settings (org_id, timezone) VALUES ($1, $2)`, org, zone); err != nil {
			t.Fatal(err)
		}
		// A rule that is due on March 2 in both orgs.
		if _, err := db.Exec(`INSERT INTO recurring_rules (org_id, amount_cents, frequency, anchor_date, next_on)
			VALUES ($1, 100, 'weekly', '2026-03-02', '2026-03-02')`, org); err != nil {
			t.Fatal(err)
		}
	}

	for range 2 { // a second run must not repeat the charge
		if err := recurringExpenses(ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	count := func(org string) (n int) {
		if err := db.QueryRow(`SELECT count(*) FROM expenses WHERE org_id = $1`, org).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if got := count(auckland); got != 1 {
		t.Errorf("Auckland org (already the 2nd): %d expenses, want 1", got)
	}
	if got := count(chicago); got != 0 {
		t.Errorf("Chicago org (still the 1st): %d expenses, want 0", got)
	}
	// The charge must carry its rule's org, so check no expense is orphaned.
	var stray int
	if err := db.QueryRow(`SELECT count(*) FROM expenses e JOIN recurring_rules r ON r.id = e.recurring_rule_id
		WHERE e.org_id <> r.org_id`).Scan(&stray); err != nil || stray != 0 {
		t.Errorf("expenses in a different org than their rule: %d %v", stray, err)
	}
}
