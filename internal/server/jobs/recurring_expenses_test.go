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
