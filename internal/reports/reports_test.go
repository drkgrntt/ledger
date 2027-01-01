package reports_test

import (
	"archive/zip"
	"bytes"
	"database/sql"
	"encoding/csv"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"ledger/internal/apperr"
	"ledger/internal/dates"
	"ledger/internal/expenses"
	"ledger/internal/invoicing"
	"ledger/internal/mileage"
	"ledger/internal/orgctx"
	"ledger/internal/reports"
	"ledger/internal/testutil"
	"ledger/internal/timetracking"
)

// Two clients, a year of activity and rows just outside it on both sides.
const fixtures = `
INSERT INTO clients (id, name, default_rate_cents) VALUES
	('00000000-0000-0000-0000-0000000000c1', 'Acme', 10000),
	('00000000-0000-0000-0000-0000000000c2', '=Evil()', 5000);
INSERT INTO invoices (id, client_id, number, status, issued_on, due_on, total_cents) VALUES
	('00000000-0000-0000-0000-0000000000a1', '00000000-0000-0000-0000-0000000000c1', 'A1', 'sent', '2026-01-01', '2026-01-31', 100000),
	('00000000-0000-0000-0000-0000000000a2', '00000000-0000-0000-0000-0000000000c2', 'A2', 'sent', '2026-12-31', '2027-01-30', 20000),
	('00000000-0000-0000-0000-0000000000a3', '00000000-0000-0000-0000-0000000000c1', 'A3', 'sent', '2025-12-31', '2026-01-30', 7000),
	('00000000-0000-0000-0000-0000000000a4', '00000000-0000-0000-0000-0000000000c1', 'V1', 'void', '2026-05-01', '2026-05-31', 999999),
	('00000000-0000-0000-0000-0000000000a5', '00000000-0000-0000-0000-0000000000c1', 'D1', 'draft', '2026-05-01', '2026-05-31', 888888);
INSERT INTO payments (invoice_id, amount_cents, paid_on) VALUES
	('00000000-0000-0000-0000-0000000000a1', 40000, '2026-01-01'),
	('00000000-0000-0000-0000-0000000000a1', 10000, '2026-12-31'),
	('00000000-0000-0000-0000-0000000000a1', 3000, '2027-01-01'),
	('00000000-0000-0000-0000-0000000000a3', 7000, '2025-12-31');
INSERT INTO categories (id, name, schedule_c_line) VALUES
	('00000000-0000-0000-0000-0000000000f1', 'Software', '18'),
	('00000000-0000-0000-0000-0000000000f2', 'Ads', '8'),
	('00000000-0000-0000-0000-0000000000f3', 'Misc', '');
INSERT INTO expenses (id, spent_on, category_id, amount_cents) VALUES
	('00000000-0000-0000-0000-0000000000e1', '2026-01-01', '00000000-0000-0000-0000-0000000000f1', 5000),
	('00000000-0000-0000-0000-0000000000e2', '2026-03-10', '00000000-0000-0000-0000-0000000000f1', -1250),
	('00000000-0000-0000-0000-0000000000e3', '2026-12-31', '00000000-0000-0000-0000-0000000000f2', 2000),
	('00000000-0000-0000-0000-0000000000e4', '2026-06-01', '00000000-0000-0000-0000-0000000000f3', 300),
	('00000000-0000-0000-0000-0000000000e5', '2026-06-02', NULL, 75),
	('00000000-0000-0000-0000-0000000000e6', '2025-12-31', '00000000-0000-0000-0000-0000000000f1', 111),
	('00000000-0000-0000-0000-0000000000e7', '2027-01-01', '00000000-0000-0000-0000-0000000000f1', 222);
INSERT INTO time_entries (client_id, work_date, duration_seconds, billable, started_at) VALUES
	('00000000-0000-0000-0000-0000000000c1', '2026-01-01', 3600, true, NULL),
	('00000000-0000-0000-0000-0000000000c1', '2026-12-31', 1800, false, NULL),
	('00000000-0000-0000-0000-0000000000c2', '2026-07-01', 7200, true, NULL),
	('00000000-0000-0000-0000-0000000000c2', '2027-01-01', 600, true, NULL),
	('00000000-0000-0000-0000-0000000000c2', '2026-07-01', 0, true, now());
INSERT INTO trips (driven_on, miles) VALUES
	('2025-12-31', 9), ('2026-01-01', 5), ('2026-02-01', 100.50), ('2026-12-31', 10), ('2027-01-01', 8);
INSERT INTO mileage_rates (effective_from, cents_per_mile) VALUES ('2026-02-01', 70);
INSERT INTO other_income (received_on, amount_cents) VALUES
	('2025-12-31', 111), ('2026-03-15', 2000), ('2026-12-31', 300), ('2027-01-01', 4444);
`

func setup(t *testing.T) *sql.DB {
	t.Helper()
	db := testutil.NewDB(t)
	testutil.OrgContext(t, db)
	if _, err := db.Exec(fixtures); err != nil {
		t.Fatal(err)
	}
	return db
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func TestYearReconcilesWithLists(t *testing.T) {
	t.Parallel()
	db := setup(t)
	ctx := testutil.ContextOf(t, db)
	r := reports.Year(2026)

	p := must(reports.PnL(ctx, db, r))
	list := must(expenses.List(ctx, db, expenses.Filter{From: r.From, To: r.To}))
	if p.IncomeCents != 50000 || p.ExpenseCents != 6125 || p.ExpenseCents != list.TotalCents {
		t.Errorf("income %d, expenses %d, list %d", p.IncomeCents, p.ExpenseCents, list.TotalCents)
	}
	if p.OtherIncomeCents != 2300 || p.TotalIncomeCents() != 52300 {
		t.Errorf("other income %d, total income %d", p.OtherIncomeCents, p.TotalIncomeCents())
	}
	if p.Mileage.TotalCents != 7735 || p.Mileage.UnratedMiles != "5.00" || !p.Mileage.HasUnrated {
		t.Errorf("mileage %+v", p.Mileage)
	}
	if p.NetCents() != 46175 || p.NetAfterMileageCents() != 38440 {
		t.Errorf("net %d, after mileage %d", p.NetCents(), p.NetAfterMileageCents())
	}
	var cats, lines []string
	for _, c := range p.Categories {
		cats = append(cats, c.Name)
	}
	for _, l := range p.Lines {
		lines = append(lines, l.Line)
	}
	if want := []string{"Ads", "Misc", "Software", "Uncategorized"}; !slices.Equal(cats, want) {
		t.Errorf("categories %v", cats)
	}
	if want := []string{"8", "18", "No line set", "Uncategorized"}; !slices.Equal(lines, want) {
		t.Errorf("lines %v", lines)
	}

	months := must(reports.Monthly(ctx, db, r))
	income, spent := reports.SumMonths(months)
	if len(months) != 12 || income != p.TotalIncomeCents() || spent != p.ExpenseCents ||
		months[0].IncomeCents != 40000 || months[2].IncomeCents < 2000 || months[11].ExpenseCents != 2000 || months[2].ExpenseCents != -1250 {
		t.Errorf("months %+v", months)
	}

	h := must(reports.HoursByClient(ctx, db, r))
	sum := must(timetracking.Sum(ctx, db, timetracking.Filter{From: r.From, To: r.To}))
	if h.Seconds != 12600 || h.Seconds != sum.Seconds || h.BillableSeconds != sum.BillableSeconds || h.Clients[0].Client != "=Evil()" {
		t.Errorf("hours %+v, list %+v", h, sum)
	}

	f := must(reports.Figures(ctx, db, 2026))
	trips := must(mileage.List(ctx, db, 2026, 1))
	if f.InvoicedCents != 120000 || f.CollectedCents != p.IncomeCents || f.OtherIncomeCents != 2300 || f.ExpenseCents != p.ExpenseCents ||
		f.Seconds != h.Seconds || f.Miles != "115.50" || f.Miles != trips.Miles {
		t.Errorf("figures %+v", f)
	}

	u := must(reports.UnbilledTime(ctx, db))
	all := must(timetracking.Sum(ctx, db, timetracking.Filter{From: dates.New(1900, 1, 1), To: dates.New(9999, 12, 31)}))
	if u.AmountCents != all.UnbilledCents || u.Seconds != 11400 {
		t.Errorf("unbilled %+v, time page %d", u, all.UnbilledCents)
	}
}

func TestOutstanding(t *testing.T) {
	t.Parallel()
	db := setup(t)
	ctx := testutil.ContextOf(t, db)
	// A1 is owed 100000-53000 and past due; A2 is due later; A3 is paid.
	o := must(reports.OpenInvoices(ctx, db, dates.New(2026, 6, 1)))
	if o.Count != 2 || o.OutstandingCents != 67000 || o.OverdueCount != 1 || o.OverdueCents != 47000 ||
		len(o.Invoices) != 2 || o.Invoices[0].Number != "A1" {
		t.Errorf("%+v", o)
	}
	list := must(invoicing.List(ctx, db, time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC), invoicing.Filter{}))
	if list.OutstandingCents != o.OutstandingCents {
		t.Errorf("invoice list says %d", list.OutstandingCents)
	}
	// Due today is not overdue.
	if o := must(reports.OpenInvoices(ctx, db, dates.New(2026, 1, 31))); o.OverdueCount != 0 || o.OverdueCents != 0 {
		t.Errorf("due today: %+v", o)
	}
}

func TestEmptyAndBadRanges(t *testing.T) {
	t.Parallel()
	db := testutil.NewDB(t)
	ctx := testutil.OrgContext(t, db)
	r := reports.Year(2020)
	p := must(reports.PnL(ctx, db, r))
	if p.IncomeCents != 0 || p.ExpenseCents != 0 || len(p.Categories) != 0 || p.Mileage.HasUnrated {
		t.Errorf("%+v", p)
	}
	if m := must(reports.Monthly(ctx, db, reports.Range{From: dates.New(2020, 1, 15), To: dates.New(2020, 3, 1)})); len(m) != 3 {
		t.Errorf("months %+v", m)
	}
	if o := must(reports.OpenInvoices(ctx, db, r.From)); o.Count != 0 || o.OutstandingCents != 0 {
		t.Errorf("%+v", o)
	}
	must(reports.HoursByClient(ctx, db, r))
	must(reports.UnbilledTime(ctx, db))
	if f := must(reports.Figures(ctx, db, 2020)); f.Miles != "0.00" || f.InvoicedCents != 0 {
		t.Errorf("%+v", f)
	}
	for _, bad := range []reports.Range{
		{},
		{From: r.To, To: r.From},
		{From: dates.New(1, 1, 1), To: r.To},
		{From: dates.New(1900, 1, 1), To: r.To},
	} {
		_, errP := reports.PnL(ctx, db, bad)
		_, errM := reports.Monthly(ctx, db, bad)
		_, errH := reports.HoursByClient(ctx, db, bad)
		for _, err := range []error{errP, errM, errH} {
			if _, ok := apperr.Message(err); !ok {
				t.Errorf("%v: %v", bad, err)
			}
		}
	}
}

func TestSafeCell(t *testing.T) {
	for in, want := range map[string]string{
		"=1+1": "'=1+1", "+cmd": "'+cmd", "-2+3": "'-2+3", "@x": "'@x", "\tx": "'\tx", "\rx": "'\rx",
		"-12.50": "-12.50", "-5": "-5", "+1.5": "+1.5", "": "", "plain": "plain", "a=b": "a=b",
	} {
		if got := reports.SafeCell(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func export(t *testing.T, s *reports.Stream, err error) []byte {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var buf bytes.Buffer
	if err := s.Write(&buf); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// A new table or column must be exported or excluded on purpose.
func TestExportCoversTheSchema(t *testing.T) {
	t.Parallel()
	db := testutil.NewDB(t)
	excluded := []string{"users.password_hash", "api_tokens.token_hash", "receipts.bytes",
		// A forgot password or change email link that is still waiting.
		"users.reset_token_hash", "users.reset_expires_at", "users.new_email",
		"users.email_token_hash", "users.email_expires_at",
		// An invite not yet accepted, which is gone within days.
		"invites.id", "invites.email", "invites.token_hash", "invites.invited_by_user_id",
		"invites.expires_at", "invites.created_at"}
	exported := map[string][]string{}
	for _, table := range reports.ExportTables {
		exported[table.Name] = table.Columns
	}
	// Sign-ins are not the org's books: sessions, and apps connected over MCP.
	// Nor are usage counts.
	rows, err := db.Query(`SELECT table_name, column_name FROM information_schema.columns
		WHERE table_schema = 'public' AND table_name NOT IN ('sessions', 'goose_db_version',
			'oauth_clients', 'oauth_grants', 'oauth_tokens', 'usage_counts')`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var table, column string
		if err := rows.Scan(&table, &column); err != nil {
			t.Fatal(err)
		}
		n++
		// The export is of one org: which org each row belongs to, the orgs and
		// who is in them, and time entries' user ids stay out of it. (A shared
		// org's time export names who logged each entry instead.)
		if column == "org_id" || table == "orgs" || table == "memberships" || table+"."+column == "time_entries.user_id" {
			if slices.Contains(exported[table], column) {
				t.Errorf("%s.%s: exported, but the export is of one org", table, column)
			}
			continue
		}
		if got := slices.Contains(exported[table], column); got == slices.Contains(excluded, table+"."+column) {
			t.Errorf("%s.%s: exported = %v", table, column, got)
		}
	}
	if n < 100 {
		t.Errorf("only %d columns seen", n)
	}
}

func TestExportTables(t *testing.T) {
	t.Parallel()
	db := setup(t)
	ctx := testutil.ContextOf(t, db)
	if _, err := db.Exec(`
		INSERT INTO users (email, password_hash) VALUES ('a@b.co', 'SECRETHASH');
		INSERT INTO api_tokens (name, token_hash) VALUES ('t', 'SECRETTOKEN');
		INSERT INTO receipts (expense_id, filename, content_type, bytes)
			VALUES ('00000000-0000-0000-0000-0000000000e1', 'r.pdf', 'application/pdf', 'SECRETBYTES')`); err != nil {
		t.Fatal(err)
	}
	org, err := orgctx.From(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, table := range reports.ExportTables {
		s, err := reports.OpenTable(ctx, db, table.Name)
		out := export(t, s, err)
		records := must(csv.NewReader(bytes.NewReader(out)).ReadAll())
		var count int
		inOrg := "SELECT count(*) FROM " + table.Name + " WHERE org_id = $1"
		if table.Name == "users" {
			inOrg = "SELECT count(*) FROM users WHERE id IN (SELECT user_id FROM memberships WHERE org_id = $1)"
		}
		if err := db.QueryRow(inOrg, org).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if len(records) != count+1 {
			t.Errorf("%s: %d records for %d rows", table.Name, len(records), count)
		}
		if strings.Contains(string(out), "SECRET") {
			t.Errorf("%s leaks: %s", table.Name, out)
		}
	}
	s, err := reports.OpenTable(ctx, db, "clients")
	if out := string(export(t, s, err)); !strings.Contains(out, "'=Evil()") {
		t.Errorf("formula not guarded: %s", out)
	}
	s, err = reports.OpenTable(ctx, db, "expenses")
	if out := string(export(t, s, err)); !strings.Contains(out, ",-1250,") {
		t.Errorf("negative changed: %s", out)
	}
	for _, name := range []string{"sessions", "nope", ""} {
		if _, err := reports.OpenTable(ctx, db, name); !errors.Is(err, apperr.ErrNotFound) {
			t.Errorf("%q: %v", name, err)
		}
	}
}

func TestExportReceipts(t *testing.T) {
	t.Parallel()
	db := setup(t)
	ctx := testutil.ContextOf(t, db)
	if _, err := db.Exec(`
		INSERT INTO receipts (expense_id, filename, content_type, bytes) VALUES
		('00000000-0000-0000-0000-0000000000e1', '../../etc/x.pdf', 'application/pdf', 'one'),
		('00000000-0000-0000-0000-0000000000e1', '../../etc/x.pdf', 'application/pdf', 'two'),
		('00000000-0000-0000-0000-0000000000e3', '..\evil.exe', 'text/html', 'three')`); err != nil {
		t.Fatal(err)
	}
	s, err := reports.OpenReceipts(ctx, db)
	out := export(t, s, err)
	z := must(zip.NewReader(bytes.NewReader(out), int64(len(out))))
	files := map[string]string{}
	for _, f := range z.File {
		if strings.ContainsAny(f.Name, `/\`) {
			t.Errorf("unsafe name %q", f.Name)
		}
		rc := must(f.Open())
		files[f.Name] = string(must(io.ReadAll(rc)))
		rc.Close()
	}
	if len(files) != 4 {
		t.Fatalf("names are not unique: %v", files)
	}
	manifest := must(csv.NewReader(strings.NewReader(files["manifest.csv"])).ReadAll())
	var got []string
	for _, row := range manifest[1:] {
		got = append(got, files[row[0]]+" "+row[2][34:])
	}
	slices.Sort(got)
	if want := []string{"one e1", "three e3", "two e1"}; !slices.Equal(got, want) {
		t.Errorf("manifest maps %v", got)
	}

	empty, err := reports.OpenReceipts(ctx, testutil.NewDB(t))
	out = export(t, empty, err)
	if z := must(zip.NewReader(bytes.NewReader(out), int64(len(out)))); len(z.File) != 1 {
		t.Errorf("empty zip has %d files", len(z.File))
	}
}
