package database_test

import (
	"context"
	"testing"

	"ledger/internal/database"
	"ledger/internal/testutil"
)

// ownedByOrg is every table that gets an org_id, with how many rows the test seeds.
var ownedByOrg = []string{"clients", "projects", "invoices", "invoice_lines", "time_entries", "payments",
	"categories", "vendors", "recurring_rules", "expenses", "receipts", "recurring_runs", "trips",
	"mileage_rates", "other_income", "api_tokens", "sessions", "business_settings"}

// The deployed database has one account and no orgs. Moving to the org schema
// must put all of it in one org, lose nothing, and roll back cleanly.
func TestMigrationPutsExistingDataInOneOrgAndRollsBack(t *testing.T) {
	ctx := context.Background()
	db := testutil.NewDB(t)
	if err := database.MigrateTo(ctx, db, 2); err != nil {
		t.Fatal(err)
	}
	exec := func(q string) {
		t.Helper()
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%v\n%s", err, q)
		}
	}
	const (
		client  = "'00000000-0000-0000-0000-00000000c001'"
		project = "'00000000-0000-0000-0000-00000000c002'"
		invoice = "'00000000-0000-0000-0000-00000000c003'"
		line    = "'00000000-0000-0000-0000-00000000c004'"
		cat     = "'00000000-0000-0000-0000-00000000c005'"
		vendor  = "'00000000-0000-0000-0000-00000000c006'"
		rule    = "'00000000-0000-0000-0000-00000000c007'"
		expense = "'00000000-0000-0000-0000-00000000c008'"
	)
	// The data as it is in production: made by the old code, with no org.
	exec(`INSERT INTO users (email, password_hash) VALUES ('old@example.test', 'x'), ('second@example.test', 'x')`)
	exec(`UPDATE business_settings SET name = 'Old Business', next_invoice_number = 42`)
	exec(`INSERT INTO clients (id, name) VALUES (` + client + `, 'Old Client')`)
	exec(`INSERT INTO projects (id, client_id, name) VALUES (` + project + `, ` + client + `, 'Old Project')`)
	exec(`INSERT INTO invoices (id, client_id, number, issued_on, due_on) VALUES (` + invoice + `, ` + client + `, '0000041', '2026-01-01', '2026-01-31')`)
	exec(`INSERT INTO invoice_lines (id, invoice_id, unit_cents, amount_cents) VALUES (` + line + `, ` + invoice + `, 100, 100)`)
	exec(`INSERT INTO time_entries (client_id, project_id, work_date, duration_seconds, invoice_line_id) VALUES (` + client + `, ` + project + `, '2026-01-02', 3600, ` + line + `)`)
	exec(`INSERT INTO time_entries (client_id, work_date, started_at) VALUES (` + client + `, '2026-01-03', now())`)
	exec(`INSERT INTO payments (invoice_id, amount_cents, paid_on) VALUES (` + invoice + `, 50, '2026-02-01')`)
	exec(`INSERT INTO categories (id, name) VALUES (` + cat + `, 'Old Category')`)
	exec(`INSERT INTO vendors (id, name) VALUES (` + vendor + `, 'Old Vendor')`)
	exec(`INSERT INTO recurring_rules (id, vendor_id, category_id, amount_cents, frequency, anchor_date, next_on)
		VALUES (` + rule + `, ` + vendor + `, ` + cat + `, 500, 'monthly', '2026-01-01', '2027-01-01')`)
	exec(`INSERT INTO expenses (id, spent_on, vendor_id, category_id, client_id, amount_cents, recurring_rule_id)
		VALUES (` + expense + `, '2026-04-01', ` + vendor + `, ` + cat + `, ` + client + `, 500, ` + rule + `)`)
	exec(`INSERT INTO receipts (expense_id, filename, content_type, bytes) VALUES (` + expense + `, 'old.txt', 'text/plain', 'old')`)
	exec(`INSERT INTO recurring_runs (rule_id, occurs_on, expense_id) VALUES (` + rule + `, '2026-04-01', ` + expense + `)`)
	exec(`INSERT INTO trips (driven_on, miles, client_id) VALUES ('2026-05-01', 12.5, ` + client + `)`)
	exec(`INSERT INTO mileage_rates (effective_from, cents_per_mile) VALUES ('2026-01-01', 70)`)
	exec(`INSERT INTO other_income (received_on, amount_cents) VALUES ('2026-06-01', 100)`)
	exec(`INSERT INTO api_tokens (name, token_hash) VALUES ('old token', 'old-hash')`)
	exec(`INSERT INTO sessions (user_id, token_hash, rotated_at, expires_at)
		SELECT id, 'old-session', now(), now() + interval '1 day' FROM users WHERE email = 'old@example.test'`)

	counts := func() map[string]int {
		out := map[string]int{}
		for _, table := range append([]string{"users"}, ownedByOrg...) {
			var n int
			if err := db.QueryRow("SELECT count(*) FROM " + table).Scan(&n); err != nil {
				t.Fatal(err)
			}
			out[table] = n
		}
		return out
	}
	before := counts()
	if before["business_settings"] != 1 || before["clients"] != 1 || before["time_entries"] != 2 {
		t.Fatalf("seed went wrong: %v", before)
	}

	for round := 1; round <= 2; round++ { // up, down, and up again
		if err := database.MigrateTo(ctx, db, 6); err != nil {
			t.Fatalf("round %d up: %v", round, err)
		}
		var orgs, members, owners int
		if err := db.QueryRow(`SELECT (SELECT count(*) FROM orgs), (SELECT count(*) FROM memberships),
			(SELECT count(*) FROM memberships WHERE role = 'owner')`).Scan(&orgs, &members, &owners); err != nil {
			t.Fatal(err)
		}
		if orgs != 1 || members != 2 || owners != 2 {
			t.Errorf("round %d: orgs=%d memberships=%d owners=%d, want 1, 2, 2", round, orgs, members, owners)
		}
		for table, n := range counts() {
			if n != before[table] {
				t.Errorf("round %d: %s has %d rows, had %d", round, table, n, before[table])
			}
		}
		for _, table := range ownedByOrg {
			var stray int
			if err := db.QueryRow(`SELECT count(*) FROM ` + table + ` WHERE org_id IS DISTINCT FROM (SELECT id FROM orgs)`).Scan(&stray); err != nil {
				t.Fatal(err)
			}
			if stray != 0 {
				t.Errorf("round %d: %d rows of %s are not in the org", round, stray, table)
			}
		}
		// The business profile moved with the data, and the timers and entries
		// belong to the oldest user.
		var name string
		var next int64
		if err := db.QueryRow(`SELECT name, next_invoice_number FROM business_settings`).Scan(&name, &next); err != nil || name != "Old Business" || next != 42 {
			t.Errorf("round %d: business settings %q %d (%v)", round, name, next, err)
		}
		var nobody int
		if err := db.QueryRow(`SELECT count(*) FROM time_entries WHERE user_id IS DISTINCT FROM
			(SELECT id FROM users ORDER BY created_at, id LIMIT 1)`).Scan(&nobody); err != nil || nobody != 0 {
			t.Errorf("round %d: %d time entries are not the oldest user's (%v)", round, nobody, err)
		}
		if round == 1 {
			if err := database.MigrateTo(ctx, db, 2); err != nil {
				t.Fatalf("down: %v", err)
			}
			for table, n := range counts() {
				if n != before[table] {
					t.Errorf("after down: %s has %d rows, had %d", table, n, before[table])
				}
			}
			var tables int
			if err := db.QueryRow(`SELECT count(*) FROM information_schema.tables WHERE table_name IN ('orgs', 'memberships')`).Scan(&tables); err != nil || tables != 0 {
				t.Errorf("after down: %d org tables remain (%v)", tables, err)
			}
			// The old code's inserts work again against the rolled-back schema.
			exec(`INSERT INTO clients (name) VALUES ('Written after rollback')`)
			exec(`DELETE FROM clients WHERE name = 'Written after rollback'`)
			if err := db.QueryRow(`SELECT name, next_invoice_number FROM business_settings`).Scan(&name, &next); err != nil || name != "Old Business" || next != 42 {
				t.Errorf("after down: business settings %q %d (%v)", name, next, err)
			}
		}
	}
}

// A new install, or a test, has no data and so gets no org.
func TestMigrationMakesNoOrgForAnEmptyDatabase(t *testing.T) {
	db := testutil.NewDB(t)
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM orgs`).Scan(&n); err != nil || n != 0 {
		t.Errorf("%d orgs in a new database (%v)", n, err)
	}
}

// Rows in a table nobody thought of (here only a category) still get the
// backfill, instead of leaving a NULL org_id that stops 00005.
func TestMigrationBackfillsADatabaseWithOnlyLookupRows(t *testing.T) {
	ctx := context.Background()
	db := testutil.NewDB(t)
	if err := database.MigrateTo(ctx, db, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO categories (name) VALUES ('Lonely')`); err != nil {
		t.Fatal(err)
	}
	if err := database.MigrateTo(ctx, db, 6); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	var orgs, inOrg int
	if err := db.QueryRow(`SELECT (SELECT count(*) FROM orgs), (SELECT count(*) FROM categories WHERE org_id IN (SELECT id FROM orgs))`).Scan(&orgs, &inOrg); err != nil || orgs != 1 || inOrg != 1 {
		t.Errorf("orgs=%d categories in the org=%d (%v)", orgs, inOrg, err)
	}
}

// Rolling back once a second org exists would merge two businesses' books, so it
// is refused and nothing changes.
func TestRollbackIsRefusedOnceASecondOrgExists(t *testing.T) {
	ctx := context.Background()
	db := testutil.NewDB(t)
	if _, err := db.Exec(`INSERT INTO orgs (name) VALUES ('One'), ('Two')`); err != nil {
		t.Fatal(err)
	}
	if err := database.MigrateTo(ctx, db, 2); err == nil {
		t.Fatal("rollback with two orgs was allowed")
	}
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM orgs`).Scan(&n); err != nil || n != 2 {
		t.Errorf("orgs after the refused rollback: %d (%v)", n, err)
	}
}
