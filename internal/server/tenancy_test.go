package server_test

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"

	"ledger/internal/apitokens"
	"ledger/internal/orgctx"
	"ledger/internal/server/deps"
)

// Two orgs, each with one record of every kind. Text in org B says "Bravo" and
// its amounts are 22.22 and 70.70, text in org A says "Alpha" and its amounts
// are 11.11 and 50.50, so a leak shows up whether it is text or a total. The
// user signs in to org A and must never see or change org B.

const unknownID = "00000000-0000-0000-0000-000000000001"

type orgData struct {
	org, user, client, project, invoice, line, entry, timer, payment         string
	category, vendor, expense, receipt, rule, run, trip, rate, income, token string
	invoiceNumber, categoryName                                              string
}

// webClient is a signed-in browser.
type webClient struct {
	t      *testing.T
	app    *fiber.App
	cookie string
}

func (c webClient) get(path string, want ...string) string {
	c.t.Helper()
	res, body := do(c.t, c.app, "GET", path, opts{cookie: c.cookie})
	if res.StatusCode != 200 {
		c.t.Fatalf("GET %s: %d %.200s", path, res.StatusCode, body)
	}
	for _, w := range want {
		if !strings.Contains(body, w) {
			c.t.Errorf("GET %s: missing %q", path, w)
		}
	}
	return body
}

type twoOrgs struct {
	t    *testing.T
	d    deps.Deps
	a, b orgData
	web  webClient // signed in as a user of org A only
}

func seed(t *testing.T, d deps.Deps, word, user string, expenseCents, paymentCents int) orgData {
	t.Helper()
	var o orgData
	one := func(dest *string, q string, args ...any) {
		t.Helper()
		if err := d.DB.QueryRow(q, args...).Scan(dest); err != nil {
			t.Fatalf("seed %s: %v", word, err)
		}
	}
	o.invoiceNumber, o.categoryName = word+"-1", word+" Category"
	one(&o.org, `INSERT INTO orgs (name) VALUES ($1) RETURNING id`, word+" Org")
	o.user = user
	one(&o.client, `INSERT INTO clients (org_id, name, email) VALUES ($1, $2, $3) RETURNING id`, o.org, word+" Client", strings.ToLower(word)+"-client@example.test")
	one(&o.project, `INSERT INTO projects (org_id, client_id, name) VALUES ($1, $2, $3) RETURNING id`, o.org, o.client, word+" Project")
	one(&o.invoice, `INSERT INTO invoices (org_id, client_id, number, status, issued_on, due_on, subtotal_cents, total_cents, notes)
		VALUES ($1, $2, $3, 'sent', '2026-01-01', '2026-01-31', 100000, 100000, $4) RETURNING id`, o.org, o.client, o.invoiceNumber, word+" invoice notes")
	one(&o.line, `INSERT INTO invoice_lines (org_id, invoice_id, description, unit_cents, amount_cents) VALUES ($1, $2, $3, 100000, 100000) RETURNING id`, o.org, o.invoice, word+" line")
	one(&o.entry, `INSERT INTO time_entries (org_id, user_id, client_id, project_id, work_date, duration_seconds, note)
		VALUES ($1, $2, $3, $4, '2026-02-01', 3600, $5) RETURNING id`, o.org, o.user, o.client, o.project, word+" entry")
	one(&o.timer, `INSERT INTO time_entries (org_id, user_id, client_id, work_date, started_at, note)
		VALUES ($1, $2, $3, '2026-02-02', now(), $4) RETURNING id`, o.org, o.user, o.client, word+" timer")
	one(&o.payment, `INSERT INTO payments (org_id, invoice_id, amount_cents, paid_on, note) VALUES ($1, $2, $3, '2026-03-01', $4) RETURNING id`, o.org, o.invoice, paymentCents, word+" payment")
	one(&o.category, `INSERT INTO categories (org_id, name) VALUES ($1, $2) RETURNING id`, o.org, o.categoryName)
	one(&o.vendor, `INSERT INTO vendors (org_id, name) VALUES ($1, $2) RETURNING id`, o.org, word+" Vendor")
	one(&o.expense, `INSERT INTO expenses (org_id, spent_on, vendor_id, category_id, amount_cents, note)
		VALUES ($1, '2026-04-01', $2, $3, $4, $5) RETURNING id`, o.org, o.vendor, o.category, expenseCents, word+" expense")
	one(&o.receipt, `INSERT INTO receipts (org_id, expense_id, filename, content_type, bytes) VALUES ($1, $2, $3, 'text/plain', $4) RETURNING id`, o.org, o.expense, word+"-receipt.txt", []byte(word+" receipt"))
	one(&o.rule, `INSERT INTO recurring_rules (org_id, vendor_id, category_id, amount_cents, note, frequency, anchor_date, next_on, ends_on)
		VALUES ($1, $2, $3, 500, $4, 'monthly', '2026-01-01', '2027-01-01', '2027-06-01') RETURNING id`, o.org, o.vendor, o.category, word+" rule")
	one(&o.run, `INSERT INTO recurring_runs (org_id, rule_id, occurs_on, expense_id) VALUES ($1, $2, '2026-04-01', $3) RETURNING id`, o.org, o.rule, o.expense)
	one(&o.trip, `INSERT INTO trips (org_id, driven_on, miles, purpose, client_id) VALUES ($1, '2026-05-01', 12.5, $2, $3) RETURNING id`, o.org, word+" trip", o.client)
	one(&o.rate, `INSERT INTO mileage_rates (org_id, effective_from, cents_per_mile) VALUES ($1, '2026-01-01', 70) RETURNING id`, o.org)
	one(&o.income, `INSERT INTO other_income (org_id, received_on, amount_cents, payer) VALUES ($1, '2026-06-01', 100, $2) RETURNING id`, o.org, word+" Payer")
	one(&o.token, `INSERT INTO api_tokens (org_id, name, token_hash, can_write) VALUES ($1, $2, $3, true) RETURNING id`, o.org, word+" token", word+"-hash")
	return o
}

func newTwoOrgs(t *testing.T) twoOrgs {
	t.Helper()
	app, d := newApp(t)
	form := addUser(t, d) // a@b.co, used for org A's sign-in

	// The users are named after their org and seeded by hand. addUser put the
	// first in the shared test org, which this test does not use.
	var alpha, bravo string
	if err := d.DB.QueryRow(`UPDATE users SET email = 'alpha@b.co' RETURNING id`).Scan(&alpha); err != nil {
		t.Fatal(err)
	}
	form.Set("email", "alpha@b.co")
	if err := d.DB.QueryRow(`INSERT INTO users (email, password_hash) VALUES ('bravo@b.co', 'unused') RETURNING id`).Scan(&bravo); err != nil {
		t.Fatal(err)
	}
	x := twoOrgs{t: t, d: d}
	x.a = seed(t, d, "Alpha", alpha, 1111, 5050)
	x.b = seed(t, d, "Bravo", bravo, 2222, 7070)
	// Each org has exactly one business profile.
	if _, err := d.DB.Exec(`DELETE FROM business_settings`); err != nil {
		t.Fatal(err)
	}
	for _, o := range []struct{ org, name string }{{x.a.org, "Alpha Business"}, {x.b.org, "Bravo Business"}} {
		if _, err := d.DB.Exec(`INSERT INTO business_settings (org_id, name) VALUES ($1, $2)`, o.org, o.name); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.DB.Exec(`DELETE FROM memberships`); err != nil {
		t.Fatal(err)
	}
	for _, o := range []orgData{x.a, x.b} {
		if _, err := d.DB.Exec(`INSERT INTO memberships (user_id, org_id, role) VALUES ($1, $2, 'owner')`, o.user, o.org); err != nil {
			t.Fatal(err)
		}
	}
	res, _ := do(t, app, "POST", "/login", opts{form: form})
	if cookieFrom(res) == nil {
		t.Fatalf("login: %d", res.StatusCode)
	}
	x.web = webClient{t, app, cookieFrom(res).Value}
	return x
}

// tokenFor makes an API token that belongs to one org.
func (x twoOrgs) tokenFor(org, name string, canWrite bool) string {
	x.t.Helper()
	id, err := uuid.Parse(org)
	if err != nil {
		x.t.Fatal(err)
	}
	ctx := orgctx.With(context.Background(), id)
	owner, err := x.d.Auth.OldestOwner(ctx, id)
	if err != nil {
		x.t.Fatal(err)
	}
	secret, err := apitokens.Create(orgctx.WithUser(ctx, owner), x.d.DB, name, canWrite)
	if err != nil {
		x.t.Fatal(err)
	}
	return secret
}

var ownedTables = []string{"clients", "projects", "invoices", "invoice_lines", "time_entries", "payments",
	"categories", "vendors", "recurring_rules", "expenses", "receipts", "recurring_runs", "trips",
	"mileage_rates", "other_income", "business_settings", "api_tokens"}

// fingerprint is a hash of every row an org owns, so any change to org B's
// data, however small, shows up.
func (x twoOrgs) fingerprint(org string) string {
	x.t.Helper()
	var all []string
	for _, table := range ownedTables {
		var s *string
		q := `SELECT md5(string_agg(t::text, '|' ORDER BY t.id)) FROM ` + table + ` t WHERE t.org_id = $1`
		if err := x.d.DB.QueryRow(q, org).Scan(&s); err != nil {
			x.t.Fatal(err)
		}
		if s != nil {
			all = append(all, table+"="+*s)
		}
	}
	return strings.Join(all, ",")
}

// crossOrgReferences counts rows of org A that point at a row of org B, by
// following every foreign key between owned tables.
func (x twoOrgs) crossOrgReferences() int {
	x.t.Helper()
	rows, err := x.d.DB.Query(`SELECT child.relname, a.attname, parent.relname
		FROM pg_constraint c
		JOIN pg_class child ON child.oid = c.conrelid
		JOIN pg_class parent ON parent.oid = c.confrelid
		JOIN pg_attribute a ON a.attrelid = c.conrelid AND a.attnum = c.conkey[1]
		WHERE c.contype = 'f' AND child.relname = ANY($1) AND parent.relname = ANY($1)`, ownedTablesArray())
	if err != nil {
		x.t.Fatal(err)
	}
	type fk struct{ child, col, parent string }
	var fks []fk
	for rows.Next() {
		var f fk
		if err := rows.Scan(&f.child, &f.col, &f.parent); err != nil {
			x.t.Fatal(err)
		}
		fks = append(fks, f)
	}
	rows.Close()
	if len(fks) < 15 {
		x.t.Fatalf("only %d foreign keys found between owned tables", len(fks))
	}
	var total int
	for _, f := range fks {
		var n int
		// Names come from the catalog, not from a request.
		q := fmt.Sprintf(`SELECT count(*) FROM %s c WHERE c.org_id = $1 AND c.%s IN (SELECT id FROM %s WHERE org_id = $2)`, f.child, f.col, f.parent)
		if err := x.d.DB.QueryRow(q, x.a.org, x.b.org).Scan(&n); err != nil {
			x.t.Fatal(err)
		}
		total += n
	}
	return total
}

func ownedTablesArray() any { return "{" + strings.Join(ownedTables, ",") + "}" }

type routeCase struct {
	route string
	ids   map[string]string
	form  url.Values
}

func ids(kv ...string) map[string]string {
	m := map[string]string{}
	for i := 0; i < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	return m
}

func (c routeCase) path() string {
	_, p, _ := strings.Cut(c.route, " ")
	for k, v := range c.ids {
		p = strings.Replace(p, ":"+k, v, 1)
	}
	return p
}

func (c routeCase) method() string { m, _, _ := strings.Cut(c.route, " "); return m }

// casesFor lists a request for every route that takes an id, aimed at target's
// records. Forms are valid and use my own records for anything else they need,
// so only the target's id can make the request fail.
func casesFor(t, m orgData) []routeCase {
	f := func(kv ...string) url.Values {
		v := url.Values{}
		for i := 0; i < len(kv); i += 2 {
			v.Set(kv[i], kv[i+1])
		}
		return v
	}
	expense := f("date", "2026-04-02", "vendor", "Hijacked", "category", m.category, "amount", "1.00")
	return []routeCase{
		{"GET /clients/:id", ids("id", t.client), nil},
		{"GET /clients/:id/edit", ids("id", t.client), nil},
		{"POST /clients/:id", ids("id", t.client), f("name", "Hijacked")},
		{"POST /clients/:id/archive", ids("id", t.client), f()},
		{"POST /clients/:id/unarchive", ids("id", t.client), f()},
		{"POST /clients/:id/projects", ids("id", t.client), f("name", "Hijacked")},
		{"GET /projects/:id/edit", ids("id", t.project), nil},
		{"POST /projects/:id", ids("id", t.project), f("name", "Hijacked")},
		{"POST /projects/:id/archive", ids("id", t.project), f()},

		{"GET /expenses/:id", ids("id", t.expense), nil},
		{"GET /expenses/:id/delete", ids("id", t.expense), nil},
		{"POST /expenses/:id", ids("id", t.expense), expense},
		{"POST /expenses/:id/delete", ids("id", t.expense), f()},
		{"POST /expenses/:id/receipts", ids("id", t.expense), f()},
		{"GET /expenses/:id/receipts/:receipt", ids("id", t.expense, "receipt", t.receipt), nil},
		{"GET /expenses/:id/receipts/:receipt", ids("id", m.expense, "receipt", t.receipt), nil},
		{"GET /expenses/:id/receipts/:receipt/delete", ids("id", t.expense, "receipt", t.receipt), nil},
		{"GET /expenses/:id/receipts/:receipt/delete", ids("id", m.expense, "receipt", t.receipt), nil},
		{"POST /expenses/:id/receipts/:receipt/delete", ids("id", t.expense, "receipt", t.receipt), f()},
		{"POST /expenses/:id/receipts/:receipt/delete", ids("id", m.expense, "receipt", t.receipt), f()},

		{"GET /invoices/:id", ids("id", t.invoice), nil},
		{"GET /invoices/:id/edit", ids("id", t.invoice), nil},
		{"GET /invoices/:id/email", ids("id", t.invoice), nil},
		{"GET /invoices/:id/pdf", ids("id", t.invoice), nil},
		{"POST /invoices/:id", ids("id", t.invoice), f("client_id", m.client, "issued_on", "2026-01-02", "due_on", "2026-02-01", "notes", "Hijacked")},
		{"POST /invoices/:id/delete", ids("id", t.invoice), f()},
		{"POST /invoices/:id/email", ids("id", t.invoice), f("to", "someone@example.test", "subject", "Hijacked", "message", "Hijacked")},
		{"POST /invoices/:id/send", ids("id", t.invoice), f()},
		{"POST /invoices/:id/void", ids("id", t.invoice), f()},
		{"POST /invoices/:id/time", ids("id", t.invoice), f("entry", t.entry)},
		{"POST /invoices/:id/payments", ids("id", t.invoice), f("amount", "1.00", "paid_on", "2026-03-02")},
		{"POST /invoices/:id/payments/:payment/delete", ids("id", t.invoice, "payment", t.payment), f()},
		{"POST /invoices/:id/payments/:payment/delete", ids("id", m.invoice, "payment", t.payment), f()},

		{"GET /mileage/:id", ids("id", t.trip), nil},
		{"GET /mileage/:id/delete", ids("id", t.trip), nil},
		{"POST /mileage/:id", ids("id", t.trip), f("date", "2026-05-02", "miles", "1", "purpose", "Hijacked")},
		{"POST /mileage/:id/delete", ids("id", t.trip), f()},

		{"GET /recurring/:id", ids("id", t.rule), nil},
		{"GET /recurring/:id/delete", ids("id", t.rule), nil},
		{"POST /recurring/:id", ids("id", t.rule), f("vendor", "Hijacked", "category", m.category, "amount", "1.00", "frequency", "monthly", "interval", "1", "start", "2026-01-01")},
		{"POST /recurring/:id/delete", ids("id", t.rule), f()},
		{"POST /recurring/:id/pause", ids("id", t.rule), f()},
		{"POST /recurring/:id/resume", ids("id", t.rule), f()},

		{"GET /time/:id/edit", ids("id", t.entry), nil},
		{"POST /time/:id", ids("id", t.entry), f("client_id", m.client, "date", "2026-02-03", "duration", "1:00", "note", "Hijacked")},
		{"POST /time/:id/delete", ids("id", t.entry), f()},
		{"POST /time/timer/:id/stop", ids("id", t.timer), f()},
		{"POST /time/timer/:id/discard", ids("id", t.timer), f()},

		{"GET /settings/categories/:id", ids("id", t.category), nil},
		{"GET /settings/categories/:id/delete", ids("id", t.category), nil},
		{"POST /settings/categories/:id", ids("id", t.category), f("name", "Hijacked", "schedule_c_line", "")},
		{"POST /settings/categories/:id/delete", ids("id", t.category), f()},
		{"GET /settings/mileage-rates/:id", ids("id", t.rate), nil},
		{"GET /settings/mileage-rates/:id/delete", ids("id", t.rate), nil},
		{"POST /settings/mileage-rates/:id", ids("id", t.rate), f("effective_from", "2026-02-01", "cents_per_mile", "1")},
		{"POST /settings/mileage-rates/:id/delete", ids("id", t.rate), f()},
		{"GET /settings/tokens/:id/revoke", ids("id", t.token), nil},
		{"POST /settings/tokens/:id/revoke", ids("id", t.token), f()},
		{"GET /settings/members/:id/remove", ids("id", t.user), nil},
		{"POST /settings/members/:id/remove", ids("id", t.user), f()},
		{"POST /settings/members/:id/role", ids("id", t.user), f("role", "member")},
	}
}

// Routes whose parameter is not a record id, with the test that covers them.
var coveredElsewhere = map[string]string{
	"GET /settings/export/tables/:table":                   "TestExportsHoldOnlyTheOrgsRows",
	"POST /settings/invites/:id/revoke":                    "TestAnotherOrgCannotRevokeAnInvite",
	"POST /settings/connected-apps/:id/revoke":             "TestOAuthSettingsAndDisconnect",
	"GET /.well-known/oauth-protected-resource/mcp/o/:org": "TestAnOrgsOwnAddress",
	"GET /mcp/o/:org":                                      "TestAnOrgsOwnAddress",
	"POST /mcp/o/:org":                                     "TestAnOrgsOwnAddress",
	"DELETE /mcp/o/:org":                                   "TestAnOrgsOwnAddress",
}

func TestOneOrgCannotReachAnothersRecordsByID(t *testing.T) {
	x := newTwoOrgs(t)
	before := x.fingerprint(x.b.org)
	for _, c := range casesFor(x.b, x.a) {
		res, body := do(t, x.web.app, c.method(), c.path(), opts{cookie: x.web.cookie, form: c.form})
		// Another org's id must look exactly like an id that does not exist.
		if res.StatusCode != http.StatusNotFound {
			t.Errorf("%s %v: %d, want 404", c.route, c.ids, res.StatusCode)
		}
		if strings.Contains(body, "Bravo") {
			t.Errorf("%s: the response shows org B's data", c.route)
		}
	}
	if after := x.fingerprint(x.b.org); after != before {
		t.Errorf("org B's data changed:\n before %s\n after  %s", before, after)
	}
}

// Without this, an app that answers 404 to everything would pass the test above.
func TestTheOwnOrgStillWorks(t *testing.T) {
	x := newTwoOrgs(t)
	var gets int
	for _, c := range casesFor(x.a, x.a) {
		if c.method() != "GET" {
			continue
		}
		gets++
		res, body := do(t, x.web.app, "GET", c.path(), opts{cookie: x.web.cookie})
		// A sent invoice is not editable, so its edit page redirects to the invoice.
		sentInvoice := c.route == "GET /invoices/:id/edit" && res.StatusCode == 303
		if res.StatusCode != 200 && !sentInvoice {
			t.Errorf("%s: %d %.120s", c.route, res.StatusCode, body)
		}
	}
	if gets < 15 {
		t.Errorf("only %d GET routes tried", gets)
	}
	x.web.get("/clients", "Alpha Client")
	x.web.get("/invoices", "Alpha-1")
	x.web.get("/settings/business", "Alpha Business")
}

// Every parameterless page, found by walking the routes so a new report cannot
// be forgotten, shows org A and never org B.
func TestOneOrgCannotSeeAnothersRecordsOnAnyPage(t *testing.T) {
	x := newTwoOrgs(t)
	var pages []string
	for _, r := range x.web.app.GetRoutes(true) {
		if r.Method != "GET" || strings.Contains(r.Path, ":") || r.Path == "/login" || r.Path == "/health" || strings.HasPrefix(r.Path, "/static") {
			continue
		}
		pages = append(pages, r.Path)
	}
	for _, extra := range []string{"/clients?q=Bravo", "/clients?archived=1", "/invoices?status=sent", "/time?from=2026-01-01&to=2026-12-31",
		"/expenses?from=2026-01-01&to=2026-12-31", "/mileage?year=2026"} {
		pages = append(pages, extra)
	}
	if len(pages) < 20 {
		t.Fatalf("only %d pages found", len(pages))
	}
	for _, path := range pages {
		res, body := do(t, x.web.app, "GET", path, opts{cookie: x.web.cookie})
		if res.StatusCode >= 500 {
			t.Errorf("GET %s: %d", path, res.StatusCode)
		}
		for _, leak := range []string{"Bravo", "22.22", "70.70", "bravo@b.co"} {
			if strings.Contains(body, leak) {
				t.Errorf("GET %s shows org B's data (%s)", path, leak)
			}
		}
	}
}

// The export builds its SQL from a table name, which the SQL lint cannot see,
// so this is its test. The users and tokens tables are scoped too.
func TestExportsHoldOnlyTheOrgsRows(t *testing.T) {
	x := newTwoOrgs(t)
	for _, table := range []string{"clients", "projects", "invoices", "invoice_lines", "time_entries", "payments", "categories",
		"vendors", "expenses", "recurring_rules", "trips", "mileage_rates", "other_income", "business_settings", "users", "api_tokens"} {
		res, body := do(t, x.web.app, "GET", "/settings/export/tables/"+table, opts{cookie: x.web.cookie})
		if res.StatusCode != 200 {
			t.Errorf("export %s: %d", table, res.StatusCode)
			continue
		}
		for _, leak := range []string{"Bravo", "bravo@b.co", "2222", "7070"} {
			if strings.Contains(body, leak) {
				t.Errorf("export %s shows org B's data (%s)", table, leak)
			}
		}
	}
	if _, body := do(t, x.web.app, "GET", "/settings/export/tables/clients", opts{cookie: x.web.cookie}); !strings.Contains(body, "Alpha Client") {
		t.Error("the export is missing org A's own clients")
	}
	res, body := do(t, x.web.app, "GET", "/settings/export/receipts.zip", opts{cookie: x.web.cookie})
	if res.StatusCode != 200 || strings.Contains(body, "Bravo") {
		t.Errorf("receipts.zip: %d, shows org B's receipt: %v", res.StatusCode, strings.Contains(body, "Bravo"))
	}
}

// A record may only point at records in its own org (rule 5). The foreign key
// alone would accept another org's id.
func TestOneOrgCannotAttachToAnothersRecords(t *testing.T) {
	x := newTwoOrgs(t)
	before, refs := x.fingerprint(x.b.org), x.crossOrgReferences()
	if refs != 0 {
		t.Fatalf("the fixture already has %d cross-org references", refs)
	}
	f := func(kv ...string) url.Values {
		v := url.Values{}
		for i := 0; i < len(kv); i += 2 {
			v.Set(kv[i], kv[i+1])
		}
		return v
	}
	mine, theirs := x.a, x.b
	for name, r := range map[string]struct {
		path string
		form url.Values
	}{
		"expense on their client":      {"/expenses", f("date", "2026-04-02", "vendor", "V", "category", mine.category, "amount", "1.00", "client", theirs.client)},
		"expense in their category":    {"/expenses", f("date", "2026-04-02", "vendor", "V", "category", theirs.category, "amount", "1.00")},
		"expense in category by name":  {"/expenses", f("date", "2026-04-02", "vendor", "V", "category", theirs.categoryName, "amount", "1.00")},
		"expense paid by their person": {"/expenses", f("date", "2026-04-02", "vendor", "V", "category", mine.category, "amount", "1.00", "paid_by", theirs.user)},
		"time on their client":         {"/time", f("client_id", theirs.client, "date", "2026-02-03", "duration", "1:00")},
		"time on their project":        {"/time", f("client_id", mine.client, "project_id", theirs.project, "date", "2026-02-03", "duration", "1:00")},
		"timer on their client":        {"/time/timer/start", f("client_id", theirs.client)},
		"invoice for their client":     {"/invoices", f("client_id", theirs.client, "issued_on", "2026-01-02", "due_on", "2026-02-01")},
		"invoice from their time":      {"/invoices/from-time", f("client_id", theirs.client, "client", theirs.client)},
		"trip for their client":        {"/mileage", f("date", "2026-05-02", "miles", "1", "client", theirs.client)},
		"rule in their category":       {"/recurring", f("vendor", "V", "category", theirs.category, "amount", "1.00", "frequency", "monthly", "interval", "1", "start", "2027-01-01")},
		"rule for their client":        {"/recurring", f("vendor", "V", "category", mine.category, "amount", "1.00", "frequency", "monthly", "interval", "1", "start", "2027-01-01", "client", theirs.client)},
		"project for their client":     {"/clients/" + theirs.client + "/projects", f("name", "Mine")},
		"payment on their invoice":     {"/invoices/" + theirs.invoice + "/payments", f("amount", "1.00", "paid_on", "2026-03-02")},
		"move my expense to theirs":    {"/expenses/" + mine.expense, f("date", "2026-04-02", "vendor", "V", "category", theirs.category, "amount", "1.00")},
		"move my time to theirs":       {"/time/" + mine.entry, f("client_id", theirs.client, "date", "2026-02-03", "duration", "1:00")},
		"my invoice to their client":   {"/invoices/" + mine.invoice, f("client_id", theirs.client, "issued_on", "2026-01-02", "due_on", "2026-02-01")},
	} {
		res, body := do(t, x.web.app, "POST", r.path, opts{cookie: x.web.cookie, form: r.form})
		if res.StatusCode < 400 || res.StatusCode >= 500 {
			t.Errorf("%s: %d, want a 4xx", name, res.StatusCode)
		}
		if strings.Contains(body, "Bravo") {
			t.Errorf("%s: the response shows org B's data", name)
		}
	}
	if got := x.crossOrgReferences(); got != 0 {
		t.Errorf("rows in org A now point at org B's records: %d", got)
	}
	if after := x.fingerprint(x.b.org); after != before {
		t.Error("org B's data changed")
	}
}

// Every route with a parameter must be covered, so a new route cannot ship
// without a cross-tenant check.
func TestEveryIDRouteHasACrossTenantCheck(t *testing.T) {
	x := newTwoOrgs(t)
	covered := map[string]bool{}
	for _, c := range casesFor(x.b, x.a) {
		covered[c.route] = true
	}
	live := map[string]bool{}
	for _, r := range x.web.app.GetRoutes(true) {
		if !strings.Contains(r.Path, ":") || r.Method == "HEAD" {
			continue
		}
		route := r.Method + " " + r.Path
		live[route] = true
		if _, other := coveredElsewhere[route]; !covered[route] && !other {
			t.Errorf("%s has no cross-tenant test: add it to casesFor", route)
		}
	}
	for route := range covered {
		if !live[route] {
			t.Errorf("casesFor lists %s, which is not a route", route)
		}
	}
	if len(live) < 40 {
		t.Errorf("only %d routes with a parameter found", len(live))
	}
}

// MCP: a token belongs to one org and cannot name another's records.

type toolCase struct {
	tool string
	args func(t, m orgData) map[string]any
	// sameAsUnknown: the answer for another org's id must match the answer for
	// an id that does not exist. Name lookups echo the name, so they skip it.
	sameAsUnknown bool
}

func unknownOrg() orgData {
	u := unknownID
	return orgData{org: u, user: u, client: u, project: u, invoice: u, line: u, entry: u, timer: u, payment: u,
		category: u, vendor: u, expense: u, receipt: u, rule: u, run: u, trip: u, rate: u, income: u, token: u,
		invoiceNumber: "Nope-1", categoryName: "Nope Category"}
}

func toolCases() []toolCase {
	a := func(f func(t, m orgData) map[string]any) func(t, m orgData) map[string]any { return f }
	return []toolCase{
		{"get_invoice", a(func(t, m orgData) map[string]any { return map[string]any{"invoice_id": t.invoice} }), true},
		{"log_time", a(func(t, m orgData) map[string]any { return map[string]any{"client_id": t.client, "duration": "1:00"} }), true},
		{"log_time", a(func(t, m orgData) map[string]any {
			return map[string]any{"client_id": m.client, "project_id": t.project, "duration": "1:00"}
		}), true},
		{"create_expense", a(func(t, m orgData) map[string]any {
			return map[string]any{"vendor": "V", "category": t.category, "amount": "1.00"}
		}), true},
		{"create_expense", a(func(t, m orgData) map[string]any {
			return map[string]any{"vendor": "V", "category": m.category, "amount": "1.00", "client_id": t.client}
		}), true},
		{"update_expense", a(func(t, m orgData) map[string]any { return map[string]any{"expense_id": t.expense, "note": "Hijacked"} }), true},
		{"update_expense", a(func(t, m orgData) map[string]any {
			return map[string]any{"expense_id": m.expense, "category": t.category}
		}), true},
		{"update_expense", a(func(t, m orgData) map[string]any {
			return map[string]any{"expense_id": m.expense, "client_id": t.client}
		}), true},
		{"log_trip", a(func(t, m orgData) map[string]any { return map[string]any{"miles": "1", "client_id": t.client} }), true},
		{"draft_invoice", a(func(t, m orgData) map[string]any {
			return map[string]any{"client_id": t.client, "lines": []any{map[string]any{"description": "x", "unit_price": "1.00"}}}
		}), true},
		{"record_payment", a(func(t, m orgData) map[string]any { return map[string]any{"invoice_id": t.invoice, "amount": "1.00"} }), true},
		{"create_recurring_rule", a(func(t, m orgData) map[string]any {
			return map[string]any{"vendor": "V", "category": t.category, "amount": "1.00", "frequency": "monthly", "starts_on": "2027-01-01"}
		}), true},
		{"create_recurring_rule", a(func(t, m orgData) map[string]any {
			return map[string]any{"vendor": "V", "category": m.category, "amount": "1.00", "frequency": "monthly", "starts_on": "2027-01-01", "client_id": t.client}
		}), true},
		{"update_recurring_rule", a(func(t, m orgData) map[string]any { return map[string]any{"rule_id": t.rule, "note": "Hijacked"} }), true},
		{"pause_recurring_rule", a(func(t, m orgData) map[string]any { return map[string]any{"rule_id": t.rule} }), true},
		{"resume_recurring_rule", a(func(t, m orgData) map[string]any { return map[string]any{"rule_id": t.rule} }), true},
		{"void_invoice", a(func(t, m orgData) map[string]any {
			return map[string]any{"invoice_id": t.invoice, "number": t.invoiceNumber}
		}), true},
		{"update_category", a(func(t, m orgData) map[string]any { return map[string]any{"category": t.category, "name": "Hijacked"} }), true},
		{"update_category", a(func(t, m orgData) map[string]any {
			return map[string]any{"category": t.categoryName, "name": "Hijacked"}
		}), false},
		{"update_mileage_rate", a(func(t, m orgData) map[string]any { return map[string]any{"rate_id": t.rate, "cents_per_mile": "1"} }), true},
	}
}

func TestAnAPITokenIsLimitedToItsOrg(t *testing.T) {
	x := newTwoOrgs(t)
	s, err := connect(t, listen(t, x.web.app), x.tokenFor(x.a.org, "Alpha write token", true))
	if err != nil {
		t.Fatal(err)
	}
	before := x.fingerprint(x.b.org)

	// Every tool is covered here, so a new tool cannot ship unchecked.
	covered := []string{"search_clients", "search_time", "search_invoices", "get_invoice", "outstanding", "search_expenses",
		"search_trips", "list_categories", "list_recurring_rules", "profit_and_loss", "get_business_settings", "list_mileage_rates",
		"create_client", "create_category", "create_mileage_rate", "update_business_settings",
		"usage_report"} // usage_test.go
	for _, c := range toolCases() {
		covered = append(covered, c.tool)
	}
	for _, name := range toolNames(t, s) {
		if !slices.Contains(covered, name) {
			t.Errorf("tool %s has no cross-tenant check: add it here", name)
		}
	}

	for _, c := range toolCases() {
		_, theirs := call(t, s, c.tool, c.args(x.b, x.a))
		_, nothing := call(t, s, c.tool, c.args(unknownOrg(), x.a))
		if theirs == "" {
			t.Errorf("%s %v: the call worked", c.tool, c.args(x.b, x.a))
			continue
		}
		if strings.Contains(theirs, "Bravo") {
			t.Errorf("%s: the error shows org B's data: %s", c.tool, theirs)
		}
		if c.sameAsUnknown && theirs != nothing {
			t.Errorf("%s: org B's id says %q, an unknown id says %q", c.tool, theirs, nothing)
		}
		// The pickers' own wording for an id that is not in the org.
		if c.sameAsUnknown && !slices.ContainsFunc([]string{"not found", "no such category", "choose a client"}, func(w string) bool {
			return strings.Contains(strings.ToLower(theirs), w)
		}) {
			t.Errorf("%s: error %q, want not found", c.tool, theirs)
		}
	}

	// Reads show org A and never org B. The positive checks keep "everything
	// came back empty" from passing.
	for _, r := range []struct {
		tool    string
		args    map[string]any
		wantOwn string
	}{
		{"search_clients", map[string]any{}, "Alpha Client"},
		{"search_clients", map[string]any{"query": "Bravo"}, ""},
		{"search_time", map[string]any{"from": "2026-01-01", "to": "2026-12-31"}, "Alpha entry"},
		{"search_invoices", map[string]any{}, "Alpha-1"},
		{"outstanding", map[string]any{}, "Alpha-1"},
		{"search_expenses", map[string]any{"from": "2026-01-01", "to": "2026-12-31"}, "Alpha expense"},
		{"search_trips", map[string]any{"year": 2026}, "Alpha trip"},
		{"list_categories", map[string]any{}, "Alpha Category"},
		{"list_recurring_rules", map[string]any{}, "Alpha rule"},
		{"get_business_settings", map[string]any{}, "Alpha Business"},
		{"list_mileage_rates", map[string]any{}, "70"},
	} {
		out, msg := call(t, s, r.tool, r.args)
		if msg != "" {
			t.Errorf("%s %v: %s", r.tool, r.args, msg)
			continue
		}
		text := strings.Join(flatten(out), " ")
		for _, leak := range []string{"Bravo", "22.22", "70.70"} {
			if strings.Contains(text, leak) {
				t.Errorf("%s %v shows org B's data (%s)", r.tool, r.args, leak)
			}
		}
		if r.wantOwn != "" && !strings.Contains(text, r.wantOwn) {
			t.Errorf("%s %v is missing org A's own %q: %s", r.tool, r.args, r.wantOwn, text)
		}
	}
	// Totals must count org A only: A spent 11.11 and was paid 50.50.
	pnl, msg := call(t, s, "profit_and_loss", map[string]any{"from": "2026-01-01", "to": "2026-12-31"})
	if msg != "" {
		t.Fatalf("profit_and_loss: %s", msg)
	}
	text := strings.Join(flatten(pnl), " ")
	for _, want := range []string{"11.11", "50.50"} {
		if !strings.Contains(text, want) {
			t.Errorf("profit_and_loss is missing org A's %s: %s", want, text)
		}
	}
	for _, leak := range []string{"22.22", "70.70", "33.33", "121.20"} {
		if strings.Contains(text, leak) {
			t.Errorf("profit_and_loss counts org B (%s): %s", leak, text)
		}
	}

	if after := x.fingerprint(x.b.org); after != before {
		t.Error("org B's data changed")
	}
	if got := x.crossOrgReferences(); got != 0 {
		t.Errorf("rows in org A now point at org B's records: %d", got)
	}
}

// Changing the business profile through a token changes that token's org only.
func TestSettingsToolsChangeOnlyTheTokensOrg(t *testing.T) {
	x := newTwoOrgs(t)
	s, err := connect(t, listen(t, x.web.app), x.tokenFor(x.a.org, "Alpha write token", true))
	if err != nil {
		t.Fatal(err)
	}
	before := x.fingerprint(x.b.org)
	must(t, s, "update_business_settings", map[string]any{"name": "Alpha Renamed", "next_invoice_number": 500})
	must(t, s, "create_category", map[string]any{"name": "Made by token"})
	must(t, s, "create_client", map[string]any{"name": "Made by token"})
	must(t, s, "create_mileage_rate", map[string]any{"effective_from": "2027-01-01", "cents_per_mile": "72"})
	if after := x.fingerprint(x.b.org); after != before {
		t.Error("a token for org A changed org B")
	}
	var name string
	var next int
	if err := x.d.DB.QueryRow(`SELECT name, next_invoice_number FROM business_settings WHERE org_id = $1`, x.a.org).Scan(&name, &next); err != nil {
		t.Fatal(err)
	}
	if name != "Alpha Renamed" || next != 500 {
		t.Errorf("org A's profile: %q %d", name, next)
	}
	for table, where := range map[string]string{"categories": "name = 'Made by token'", "clients": "name = 'Made by token'", "mileage_rates": "effective_from = '2027-01-01'"} {
		var n int
		if err := x.d.DB.QueryRow(`SELECT count(*) FROM `+table+` WHERE org_id = $1 AND `+where, x.a.org).Scan(&n); err != nil || n != 1 {
			t.Errorf("%s: %d rows made in org A, want 1 (%v)", table, n, err)
		}
	}
	// A read-only token still cannot write.
	ro, err := connect(t, listen(t, x.web.app), x.tokenFor(x.a.org, "Alpha read token", false))
	if err != nil {
		t.Fatal(err)
	}
	if _, msg := call(t, ro, "create_client", map[string]any{"name": "No"}); msg == "" {
		t.Error("a read-only token wrote")
	}
}

// New invoice numbers count up per org, not across the database.
func TestInvoiceNumbersAreCountedPerOrg(t *testing.T) {
	x := newTwoOrgs(t)
	if _, err := x.d.DB.Exec(`UPDATE business_settings SET next_invoice_number = 41 WHERE org_id = $1`, x.b.org); err != nil {
		t.Fatal(err)
	}
	s, err := connect(t, listen(t, x.web.app), x.tokenFor(x.a.org, "Alpha write token", true))
	if err != nil {
		t.Fatal(err)
	}
	must(t, s, "draft_invoice", map[string]any{"client_id": x.a.client, "lines": []any{map[string]any{"description": "x", "unit_price": "1.00"}}})
	var bNext int
	if err := x.d.DB.QueryRow(`SELECT next_invoice_number FROM business_settings WHERE org_id = $1`, x.b.org).Scan(&bNext); err != nil || bNext != 41 {
		t.Errorf("org B's counter moved: %d %v", bNext, err)
	}
}

// flatten collects every string and number in a decoded JSON value as text.
func flatten(v any) []string {
	switch v := v.(type) {
	case string:
		return []string{v}
	case float64:
		return []string{fmt.Sprint(v), fmt.Sprintf("%.2f", v)}
	case []any:
		var out []string
		for _, e := range v {
			out = append(out, flatten(e)...)
		}
		return out
	case map[string]any:
		var out []string
		for _, e := range v {
			out = append(out, flatten(e)...)
		}
		return out
	}
	return nil
}
