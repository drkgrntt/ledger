package freshbooks

import (
	"database/sql"
	"encoding/json"
	"strings"
	"testing"

	"ledger/internal/testutil"
)

func loadFixture(t *testing.T) *Raw {
	t.Helper()
	raw, err := Load("testdata")
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func n(t *testing.T, db *sql.DB, query string, args ...any) int64 {
	t.Helper()
	var v int64
	if err := db.QueryRow(query, args...).Scan(&v); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return v
}

var allTables = []string{"clients", "projects", "categories", "vendors", "invoices", "invoice_lines",
	"payments", "expenses", "recurring_rules", "time_entries", "other_income"}

func totalRows(t *testing.T, db *sql.DB) int64 {
	t.Helper()
	var sum int64
	for _, tb := range allTables {
		sum += n(t, db, "SELECT count(*) FROM "+tb)
	}
	return sum
}

func tally(r *Report, name string) Tally {
	for _, x := range r.Tallies {
		if x.Name == name {
			return x
		}
	}
	return Tally{}
}

// replaceIn changes the raw JSON of one record, to make bad data.
func replaceIn(t *testing.T, recs []json.RawMessage, old, new string) {
	t.Helper()
	for i := range recs {
		if strings.Contains(string(recs[i]), old) {
			recs[i] = json.RawMessage(strings.Replace(string(recs[i]), old, new, 1))
			return
		}
	}
	t.Fatalf("fixture has no %q", old)
}

func TestDryRunWritesNothing(t *testing.T) {
	db := testutil.NewDB(t)
	rep, err := Run(testutil.OrgContext(t, db), db, loadFixture(t), false)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Applied {
		t.Error("a dry run reported itself as applied")
	}
	if got := tally(rep, ResInvoices).Created; got != 4 {
		t.Errorf("dry run would create %d invoices, want 4", got)
	}
	if rows := totalRows(t, db); rows != 0 {
		t.Errorf("dry run left %d rows", rows)
	}
	if next := n(t, db, "SELECT next_invoice_number FROM business_settings"); next != 1 {
		t.Errorf("dry run moved next_invoice_number to %d", next)
	}
}

func TestApplyWritesExpectedRows(t *testing.T) {
	db := testutil.NewDB(t)
	ctx := testutil.OrgContext(t, db)
	rep, err := Run(ctx, db, loadFixture(t), true)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Applied {
		t.Error("apply not reported as applied")
	}
	want := map[string]int64{
		"clients": 3, "projects": 2, "categories": 2, "vendors": 2, "invoices": 4, "invoice_lines": 4,
		"payments": 2, "expenses": 3, "recurring_rules": 1, "time_entries": 4, "other_income": 2,
	}
	for tb, w := range want {
		if got := n(t, db, "SELECT count(*) FROM "+tb); got != w {
			t.Errorf("%s: %d rows, want %d", tb, got, w)
		}
	}
	for tb, wantSkipped := range map[string]int{ResPayments: 1, ResExpenses: 1, ResTime: 2} {
		if got := tally(rep, tb).Skipped; got != wantSkipped {
			t.Errorf("%s skipped %d, want %d", tb, got, wantSkipped)
		}
	}
	if !strings.Contains(strings.Join(rep.Notes, "|"), "1 receipts not imported") {
		t.Errorf("receipt count missing from notes: %v", rep.Notes)
	}

	// The deleted client exists, archived, and owns an invoice.
	if got := n(t, db, `SELECT count(*) FROM clients c JOIN invoices i ON i.client_id = c.id
		WHERE c.external_id = '103' AND c.archived_at IS NOT NULL AND i.external_id = '1002'`); got != 1 {
		t.Error("deleted client should be archived and own invoice 1002")
	}
	// A person with no organization is named from their own name; with one, they are the contact.
	if got := n(t, db, `SELECT count(*) FROM clients WHERE (external_id = '102' AND name = 'Bob Builder')
		OR (external_id = '101' AND name = 'Acme Test Co' AND contact = 'Ann Tester')`); got != 2 {
		t.Error("client names mapped wrongly")
	}
	// Project with an empty rate takes the client's rate.
	if got := n(t, db, `SELECT count(*) FROM projects WHERE external_id = '202' AND rate_cents IS NULL`); got != 1 {
		t.Error("empty project rate should be NULL")
	}
	if got := n(t, db, `SELECT count(*) FROM projects WHERE external_id = '201' AND rate_cents = 10000`); got != 1 {
		t.Error("project rate should be 10000 cents")
	}
	// Statuses, totals kept, sent_at for sent only.
	for ext, status := range map[string]string{"1001": "sent", "1002": "sent", "1003": "draft", "1004": "void"} {
		if got := n(t, db, `SELECT count(*) FROM invoices WHERE external_id = $1 AND status = $2`, ext, status); got != 1 {
			t.Errorf("invoice %s should be %s", ext, status)
		}
	}
	if got := n(t, db, `SELECT count(*) FROM invoices WHERE external_id = '1001' AND total_cents = 20000
		AND subtotal_cents = 20000 AND tax_cents = 0 AND number = '0000010' AND sent_at IS NOT NULL
		AND sent_at = '2024-01-15 00:00:00 America/Chicago'::timestamptz`); got != 1 {
		t.Error("invoice 1001 totals or sent_at wrong")
	}
	if got := n(t, db, `SELECT count(*) FROM invoices WHERE sent_at IS NOT NULL`); got != 2 {
		t.Errorf("%d invoices have sent_at, want 2 (sent ones only)", got)
	}
	if got := n(t, db, `SELECT count(*) FROM invoice_lines l JOIN invoices i ON i.id = l.invoice_id
		WHERE i.external_id = '1002' AND l.quantity = 1.5 AND l.unit_cents = 10000 AND l.amount_cents = 15000`); got != 1 {
		t.Error("invoice 1002 line wrong")
	}
	// Time: running and internal skipped, billed time locked to its line, voided invoice's time free.
	if got := n(t, db, `SELECT count(*) FROM time_entries WHERE started_at IS NOT NULL`); got != 0 {
		t.Error("an imported entry looks like a running timer")
	}
	if got := n(t, db, `SELECT count(*) FROM time_entries t JOIN invoice_lines l ON l.id = t.invoice_line_id
		JOIN invoices i ON i.id = l.invoice_id
		WHERE (t.external_id IN ('501','502') AND i.external_id = '1001')
		   OR (t.external_id = '504' AND i.external_id = '1002')`); got != 3 {
		t.Errorf("%d entries linked to the right line, want 3", got)
	}
	if got := n(t, db, `SELECT count(*) FROM time_entries WHERE external_id = '503' AND invoice_line_id IS NULL`); got != 1 {
		t.Error("time on a void invoice should be free")
	}
	if got := n(t, db, `SELECT count(*) FROM time_entries WHERE external_id = '504' AND note = '' AND work_date = '2025-03-02'`); got != 1 {
		t.Error("null note should become empty and work_date the local date")
	}
	// Expenses: vendor, category, client.
	if got := n(t, db, `SELECT count(*) FROM expenses e JOIN vendors v ON v.id = e.vendor_id
		JOIN categories c ON c.id = e.category_id JOIN clients cl ON cl.id = e.client_id
		WHERE e.external_id = '703' AND v.name = 'Paper Store' AND c.name = 'Office' AND cl.external_id = '101'
		AND e.amount_cents = 3333 AND e.note = 'paper'`); got != 1 {
		t.Error("expense 703 mapped wrongly")
	}
	// Recurring profile: inactive, next after the last imported expense (2024-02-05), expenses linked, no runs.
	if got := n(t, db, `SELECT count(*) FROM recurring_rules WHERE external_id = '801' AND NOT active
		AND frequency = 'monthly' AND interval_count = 1 AND next_on = '2024-03-05' AND ends_on IS NULL
		AND amount_cents = 1200`); got != 1 {
		t.Error("recurring rule mapped wrongly")
	}
	if got := n(t, db, `SELECT count(*) FROM expenses WHERE recurring_rule_id IS NOT NULL`); got != 2 {
		t.Errorf("%d expenses linked to the rule, want 2", got)
	}
	if got := n(t, db, `SELECT count(*) FROM recurring_runs`); got != 0 {
		t.Error("importer must not invent recurring_runs")
	}
	// Max invoice number is 13, so the counter goes to 14.
	if next := n(t, db, "SELECT next_invoice_number FROM business_settings"); next != 14 {
		t.Errorf("next_invoice_number = %d, want 14", next)
	}
	if got := n(t, db, `SELECT count(*) FROM other_income WHERE external_id = '901' AND amount_cents = 4000 AND payer = 'Test Bank'`); got != 1 {
		t.Error("other income mapped wrongly")
	}
}

func TestSecondApplyChangesNothing(t *testing.T) {
	db := testutil.NewDB(t)
	ctx := testutil.OrgContext(t, db)
	raw := loadFixture(t)
	if _, err := Run(ctx, db, raw, true); err != nil {
		t.Fatal(err)
	}
	var before []int64
	for _, tb := range allTables {
		before = append(before, n(t, db, "SELECT count(*) FROM "+tb))
	}
	stamp := n(t, db, `SELECT count(*) FROM invoices WHERE updated_at > created_at`)

	rep, err := Run(ctx, db, raw, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range rep.Tallies {
		if x.Created != 0 || x.Updated != 0 {
			t.Errorf("%s: created %d, updated %d on the second run", x.Name, x.Created, x.Updated)
		}
	}
	if tally(rep, ResInvoices).Unchanged != 4 || tally(rep, ResTime).Unchanged != 4 {
		t.Errorf("second run should report everything unchanged: %+v", rep.Tallies)
	}
	for i, tb := range allTables {
		if got := n(t, db, "SELECT count(*) FROM "+tb); got != before[i] {
			t.Errorf("%s: %d rows after second run, was %d", tb, got, before[i])
		}
	}
	if got := n(t, db, `SELECT count(*) FROM invoices WHERE updated_at > created_at`); got != stamp {
		t.Error("second run touched invoice rows")
	}
}

func TestReimportUpdatesChangedRecord(t *testing.T) {
	db := testutil.NewDB(t)
	ctx := testutil.OrgContext(t, db)
	raw := loadFixture(t)
	if _, err := Run(ctx, db, raw, true); err != nil {
		t.Fatal(err)
	}
	replaceIn(t, raw.Payments, `"200.00"`, `"199.00"`)
	rep, err := Run(ctx, db, raw, true)
	if err != nil {
		t.Fatal(err)
	}
	if tally(rep, ResPayments).Updated != 1 {
		t.Errorf("want one updated payment: %+v", rep.Tallies)
	}
	if got := n(t, db, `SELECT amount_cents FROM payments WHERE external_id = '601'`); got != 19900 {
		t.Errorf("payment = %d", got)
	}
}

func TestCutoverRefuses(t *testing.T) {
	db := testutil.NewDB(t)
	testutil.OrgContext(t, db)
	if _, err := db.Exec(`UPDATE business_settings SET cutover_at = now()`); err != nil {
		t.Fatal(err)
	}
	for _, apply := range []bool{false, true} {
		_, err := Run(testutil.ContextOf(t, db), db, loadFixture(t), apply)
		if err != ErrCutover {
			t.Errorf("apply=%v: got %v, want ErrCutover", apply, err)
		}
	}
	if rows := totalRows(t, db); rows != 0 {
		t.Errorf("%d rows written after cutover", rows)
	}
}

func TestBadDataFailsClearlyAndWritesNothing(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(t *testing.T, r *Raw)
		wantErr string
	}{
		{"unknown status", func(t *testing.T, r *Raw) { replaceIn(t, r.Invoices, `"v3_status": "paid"`, `"v3_status": "mystery"`) }, `status "mystery" is not recognised`},
		{"second tax", func(t *testing.T, r *Raw) { replaceIn(t, r.Invoices, `"taxName2": ""`, `"taxName2": "GST"`) }, "second tax"},
		{"non-USD invoice", func(t *testing.T, r *Raw) { replaceIn(t, r.Invoices, `"code": "USD"`, `"code": "CAD"`) }, `currency "CAD"`},
		{"non-USD payment", func(t *testing.T, r *Raw) { replaceIn(t, r.Payments, `"code": "USD"`, `"code": "EUR"`) }, `currency "EUR"`},
		{"unknown recurrence", func(t *testing.T, r *Raw) { replaceIn(t, r.ExpenseProfiles, `"monthly"`, `"fortnightish"`) }, "not recognised"},
		{"negative quantity", func(t *testing.T, r *Raw) { replaceIn(t, r.Invoices, `"qty": "2"`, `"qty": "-2"`) }, "invalid quantity"},
		{"invoice for unknown client", func(t *testing.T, r *Raw) { replaceIn(t, r.Invoices, `"customerid": 101`, `"customerid": 999`) }, "was not imported"},
		{"lines do not add up", func(t *testing.T, r *Raw) { replaceIn(t, r.Invoices, `"amount": "200.00"`, `"amount": "201.00"`) }, "does not match its lines"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := testutil.NewDB(t)
			testutil.OrgContext(t, db)
			raw := loadFixture(t)
			tc.mutate(t, raw)
			for _, apply := range []bool{false, true} {
				_, err := Run(testutil.ContextOf(t, db), db, raw, apply)
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("apply=%v: got %v, want error containing %q", apply, err, tc.wantErr)
				}
			}
			if rows := totalRows(t, db); rows != 0 {
				t.Errorf("%d rows written despite the error", rows)
			}
		})
	}
}

func TestNextInvoiceNumberRaisedNeverLowered(t *testing.T) {
	db := testutil.NewDB(t)
	ctx := testutil.OrgContext(t, db)
	if _, err := db.Exec(`UPDATE business_settings SET next_invoice_number = 100`); err != nil {
		t.Fatal(err)
	}
	if _, err := Run(ctx, db, loadFixture(t), true); err != nil {
		t.Fatal(err)
	}
	if next := n(t, db, "SELECT next_invoice_number FROM business_settings"); next != 100 {
		t.Errorf("next_invoice_number lowered to %d", next)
	}
}

func TestReconcile(t *testing.T) {
	db := testutil.NewDB(t)
	ctx := testutil.OrgContext(t, db)
	raw := loadFixture(t)
	if _, err := Run(ctx, db, raw, true); err != nil {
		t.Fatal(err)
	}
	rec, err := Reconcile(ctx, db, raw)
	if err != nil {
		t.Fatal(err)
	}
	if d := rec.Differences(); len(d) != 0 {
		t.Fatalf("fixtures should reconcile, got %+v", d)
	}
	var sb strings.Builder
	rec.Write(&sb)
	for _, want := range []string{"2024", "2025", "invoiced", "0 differences", "skipped payments 603", "skipped time entries 506"} {
		if !strings.Contains(sb.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, sb.String())
		}
	}
	// Spot-check a sum worked out by hand: 2024 hours are 501+502 (2h), 503 (30m).
	for _, f := range rec.Figures {
		if f.Year == 2024 && f.Name == "hours (all)" && f.Raw != 9000 {
			t.Errorf("2024 raw seconds = %d, want 9000", f.Raw)
		}
		if f.Year == 2025 && f.Name == "invoiced" && f.Raw != 15000 {
			t.Errorf("2025 invoiced = %d, want 15000 (draft and void excluded)", f.Raw)
		}
	}

	// Tamper with a row: the difference must show, in the right year.
	if _, err := db.Exec(`UPDATE payments SET amount_cents = amount_cents + 100 WHERE external_id = '601'`); err != nil {
		t.Fatal(err)
	}
	rec, err = Reconcile(ctx, db, raw)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range rec.Differences() {
		if f.Year == 2024 && f.Name == "collected" && f.Raw == 20000 && f.Ledger == 20100 {
			found = true
		}
	}
	if !found {
		t.Errorf("tampered payment not reported: %+v", rec.Differences())
	}
	// Deleting a row is reported too.
	if _, err := db.Exec(`DELETE FROM time_entries WHERE external_id = '502'`); err != nil {
		t.Fatal(err)
	}
	rec, _ = Reconcile(ctx, db, raw)
	if len(rec.Differences()) < 3 {
		t.Errorf("missing time entry should change hours and count: %+v", rec.Differences())
	}
}
