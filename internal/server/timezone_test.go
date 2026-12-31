package server_test

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"ledger/internal/apitokens"
	"ledger/internal/clients"
	cal "ledger/internal/dates"
	"ledger/internal/invoicing"
	"ledger/internal/server"
	"ledger/internal/server/deps"
	"ledger/internal/testutil"
	"ledger/internal/timetracking"
)

// A web request uses the browser's zone from the tz cookie; everything else,
// and a request without a usable cookie, uses the business zone.
func TestBrowserTimezone(t *testing.T) {
	d := deps.New(testutil.NewDB(t), true)
	// 2026-03-31 in Chicago (the business zone), 2026-04-01 in Auckland and UTC.
	now := time.Date(2026, 4, 1, 2, 0, 0, 0, time.UTC)
	d.Now = func() time.Time { return now }
	app, err := server.New(d, base)
	if err != nil {
		t.Fatal(err)
	}
	res, _ := do(t, app, "POST", "/login", opts{form: addUser(t, d)})
	ctx := testOrg(t, d)
	cookie := cookieFrom(res).Value

	const ahead = "Pacific/Auckland"
	call := func(method, path, zone string, form url.Values, status int) string {
		t.Helper()
		o := opts{cookie: cookie, form: form}
		if zone != "" {
			o.headers = map[string]string{"Cookie": "tz=" + zone}
		}
		res, body := do(t, app, method, path, o)
		if res.StatusCode != status {
			t.Fatalf("%s %s (%q): %d: %s", method, path, zone, res.StatusCode, body)
		}
		if status == 303 {
			return res.Header.Get("Location")
		}
		return body
	}

	// "Today" on a new record, across the date boundary.
	for zone, want := range map[string]string{
		ahead:                       "2026-04-01",
		"":                          "2026-03-31",
		"Local":                     "2026-03-31",
		"Not/AZone":                 "2026-03-31",
		"../etc/passwd":             "2026-03-31",
		strings.Repeat("a", 65):     "2026-03-31",
		"<script>alert(1)</script>": "2026-03-31",
	} {
		for _, path := range []string{"/expenses/new", "/mileage/new", "/invoices/new", "/recurring/new", "/time"} {
			body := call("GET", path, zone, nil, 200)
			if !strings.Contains(body, `value="`+want+`"`) {
				t.Errorf("GET %s with zone %q: today is not %s", path, zone, want)
			}
		}
	}

	// Report periods follow it too.
	for zone, want := range map[string]string{ahead: "April", "": "March"} {
		if body := call("GET", "/", zone, nil, 200); !strings.Contains(body, ">"+want+"<") {
			t.Errorf("dashboard with zone %q: not %s", zone, want)
		}
	}

	client, err := clients.Create(ctx, d.DB, clients.Input{Name: "Acme"})
	if err != nil {
		t.Fatal(err)
	}
	// A blank issue date and a timer's work date are the request's today.
	path := call("POST", "/invoices", ahead, url.Values{
		"client_id": {client.ID.String()}, "line_description": {"Work"}, "line_unit": {"10"},
	}, 303)
	body := call("GET", path, ahead, nil, 200)
	if !strings.Contains(body, "<dd>2026-04-01</dd>") {
		t.Errorf("invoice not issued on the browser's today: %s", path)
	}
	call("POST", "/time/timer/start", ahead, url.Values{"client_id": {client.ID.String()}}, 303)
	running, err := timetracking.Running(ctx, d.DB)
	if err != nil || running == nil || running.WorkDate.String() != "2026-04-01" {
		t.Errorf("timer work date: %+v %v", running, err)
	}

	// Overdue in the list is judged by the request's today.
	id, err := invoicing.Create(ctx, d.DB, now, invoicing.Input{
		ClientID: client.ID, IssuedOn: cal.New(2026, 3, 1), DueOn: cal.New(2026, 3, 31),
		Lines: []invoicing.LineInput{{Description: "Old", UnitCents: 100}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := invoicing.MarkSent(ctx, d.DB, id, now); err != nil {
		t.Fatal(err)
	}
	for zone, want := range map[string]bool{ahead: true, "": false} {
		body := call("GET", "/invoices?status=overdue", zone, nil, 200)
		if got := strings.Contains(body, id.String()); got != want {
			t.Errorf("overdue list with zone %q: listed=%v", zone, got)
		}
	}
	// Without a request zone (MCP, jobs) it is the business's.
	page, err := invoicing.List(ctx, d.DB, now, invoicing.Filter{})
	if err != nil || page.Today.String() != "2026-03-31" {
		t.Errorf("service today: %v %v", page.Today, err)
	}
	if loc, err := d.Settings.Location(ctx); err != nil || loc.String() != "America/Chicago" {
		t.Errorf("service zone: %v %v", loc, err)
	}

	// Timestamps are shown in the request's zone.
	if _, err := apitokens.Create(ctx, d.DB, "bot", false); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`UPDATE api_tokens SET last_used_at = $1`,
		`UPDATE memberships SET created_at = $1`,
	} {
		if _, err := d.DB.Exec(q, now); err != nil {
			t.Fatal(err)
		}
	}
	for path, want := range map[string][2]string{
		"/settings/tokens":  {"2026-04-01 15:00", "2026-03-31 21:00"},
		"/settings/members": {">2026-04-01<", ">2026-03-31<"},
	} {
		for i, zone := range []string{ahead, ""} {
			if body := call("GET", path, zone, nil, 200); !strings.Contains(body, want[i]) {
				t.Errorf("GET %s with zone %q: missing %q", path, zone, want[i])
			}
		}
	}

	// Every page loads the script that sets the cookie.
	if body := call("GET", "/", "", nil, 200); !strings.Contains(body, "/static/js/tz.js?v=") {
		t.Error("tz.js is not loaded")
	}
}
