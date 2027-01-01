package server_test

import (
	"strings"
	"testing"
)

func TestReportPages(t *testing.T) {
	app, d := newApp(t)
	seedInTestOrg(t, d)
	res, _ := do(t, app, "POST", "/login", opts{form: addUser(t, d)})
	cookie := cookieFrom(res).Value
	// The business's day, not the database's: they differ each evening, and at
	// year end put these rows in a year the reports don't show.
	if _, err := d.DB.Exec(`
		INSERT INTO clients (id, name, default_rate_cents) VALUES ('00000000-0000-0000-0000-0000000000c1', 'Acme', 10000);
		INSERT INTO invoices (id, client_id, number, status, issued_on, due_on, total_cents)
			VALUES ('00000000-0000-0000-0000-0000000000a1', '00000000-0000-0000-0000-0000000000c1', 'A1', 'sent', (now() AT TIME ZONE 'America/Chicago')::date, (now() AT TIME ZONE 'America/Chicago')::date - 40, 123456);
		INSERT INTO payments (invoice_id, amount_cents, paid_on) VALUES ('00000000-0000-0000-0000-0000000000a1', 3456, (now() AT TIME ZONE 'America/Chicago')::date);
		INSERT INTO expenses (spent_on, amount_cents) VALUES ((now() AT TIME ZONE 'America/Chicago')::date, -500);
		INSERT INTO time_entries (client_id, work_date, duration_seconds) VALUES ('00000000-0000-0000-0000-0000000000c1', (now() AT TIME ZONE 'America/Chicago')::date, 5400)`); err != nil {
		t.Fatal(err)
	}

	get := func(path string, status int, contains ...string) (string, string) {
		t.Helper()
		res, body := do(t, app, "GET", path, opts{cookie: cookie})
		if res.StatusCode != status {
			t.Fatalf("GET %s: %d %s", path, res.StatusCode, body)
		}
		for _, c := range contains {
			if !strings.Contains(body, c) {
				t.Errorf("GET %s: missing %q", path, c)
			}
		}
		if strings.Contains(body, "style=") && strings.HasPrefix(res.Header.Get("Content-Type"), "text/html") {
			t.Errorf("GET %s: inline style", path)
		}
		return body, res.Header.Get("Content-Disposition")
	}

	get("/", 200, "1,200.00", "150.00", "1.50 hours", "34.56", "-5.00", "<svg", "report-expense")
	get("/reports", 200, "34.56", "not tax advice", "Uncategorized")
	get("/reports?year=2001", 200, "No expenses")
	get("/reports?year=abc", 422, "Enter a year")
	get("/reports?from=2026-02-01&to=2026-01-01", 422, "before the start")
	get("/reports/hours?from=x", 422, "Choose a start")
	get("/reports/monthly?from=2001-01-01&to=2005-12-31", 200, "Jan 2001", "<svg")
	get("/reports/outstanding", 200, "1,200.00", "Overdue", "A1")
	get("/reports/hours", 200, "Acme", "1.50")
	get("/reports/profit-and-loss.csv?year=abc", 422, "Enter a year")

	for path, want := range map[string]string{
		"/reports/profit-and-loss.csv":     "income,Payments received,,34.56",
		"/reports/outstanding.csv":         "A1,Acme,",
		"/reports/hours.csv":               "Acme,1.50,1.50,5400,5400",
		"/reports/monthly.csv":             ",34.56,-5.00,39.56",
		"/settings/export/tables/clients":  "Acme",
		"/settings/export/tables/payments": ",3456,",
		"/settings/export/receipts.zip":    "manifest.csv",
	} {
		if _, disposition := get(path, 200, want); !strings.HasPrefix(disposition, "attachment; filename=") {
			t.Errorf("GET %s: %q", path, disposition)
		}
	}
	get("/settings/export", 200, "/settings/export/tables/time_entries", "receipts.zip")
	get("/settings/export/tables/sessions", 404)
}
