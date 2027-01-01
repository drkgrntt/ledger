package server_test

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"ledger/internal/apitokens"
	"ledger/internal/clients"
	"ledger/internal/expenses"
	"ledger/internal/server/deps"
)

// listen serves the real app on loopback so the SDK client can reach it.
func listen(t *testing.T, app *fiber.App) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go app.Listener(ln)                                        //nolint:errcheck // ends at shutdown
	t.Cleanup(func() { app.ShutdownWithTimeout(time.Second) }) //nolint:errcheck
	return "http://" + ln.Addr().String() + "/mcp"
}

type bearer string

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	if b != "" {
		r.Header.Set("Authorization", "Bearer "+string(b))
	}
	return http.DefaultTransport.RoundTrip(r)
}

func connect(t *testing.T, endpoint, token string) (*sdk.ClientSession, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	s, err := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx,
		&sdk.StreamableClientTransport{Endpoint: endpoint, HTTPClient: &http.Client{Transport: bearer(token)}, MaxRetries: -1}, nil)
	if err == nil {
		t.Cleanup(func() { s.Close() })
	}
	return s, err
}

func newToken(t *testing.T, d deps.Deps, canWrite bool) string {
	t.Helper()
	ensureOwner(t, d)
	secret, err := apitokens.Create(testOrg(t, d), d.DB, "test", canWrite)
	if err != nil {
		t.Fatal(err)
	}
	return secret
}

// call runs a tool and returns its JSON, or the error text.
func call(t *testing.T, s *sdk.ClientSession, name string, args map[string]any) (map[string]any, string) {
	t.Helper()
	res, err := s.CallTool(context.Background(), &sdk.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		return nil, err.Error()
	}
	text := res.Content[0].(*sdk.TextContent).Text
	if res.IsError {
		return nil, text
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("%s: %v in %s", name, err, text)
	}
	return out, ""
}

func must(t *testing.T, s *sdk.ClientSession, name string, args map[string]any) map[string]any {
	t.Helper()
	out, msg := call(t, s, name, args)
	if msg != "" {
		t.Fatalf("%s: %s", name, msg)
	}
	return out
}

func items(out map[string]any) []any { return out["items"].([]any) }

func toolNames(t *testing.T, s *sdk.ClientSession) []string {
	t.Helper()
	res, err := s.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range res.Tools {
		names = append(names, tool.Name)
	}
	return names
}

var writeTools = []string{"log_time", "create_expense", "update_expense", "log_trip", "draft_invoice", "record_payment",
	"create_recurring_rule", "update_recurring_rule", "pause_recurring_rule", "resume_recurring_rule",
	"create_client", "void_invoice", "update_business_settings", "create_category", "update_category",
	"create_mileage_rate", "update_mileage_rate"}

func TestMCPTools(t *testing.T) {
	app, d := newApp(t)
	ctx := testOrg(t, d)
	client, err := clients.Create(ctx, d.DB, clients.Input{Name: "Acme", DefaultRateCents: 10000})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := expenses.CreateCategory(ctx, d.DB, expenses.CategoryInput{Name: "Software"}); err != nil {
		t.Fatal(err)
	}
	s, err := connect(t, listen(t, app), newToken(t, d, true))
	if err != nil {
		t.Fatal(err)
	}
	cid := client.ID.String()

	names := toolNames(t, s)
	for _, n := range names {
		if strings.Contains(n, "delete") || strings.Contains(n, "send") {
			t.Errorf("forbidden tool %s", n)
		}
	}
	for _, n := range writeTools {
		if !slices.Contains(names, n) {
			t.Errorf("missing %s in %v", n, names)
		}
	}

	if got := items(must(t, s, "search_clients", map[string]any{"query": "acm"})); len(got) != 1 {
		t.Errorf("search_clients: %v", got)
	}
	if got := items(must(t, s, "search_clients", map[string]any{"query": "zzz"})); len(got) != 0 {
		t.Errorf("search_clients miss: %v", got)
	}

	must(t, s, "log_time", map[string]any{"client_id": cid, "duration": "1:30", "note": "work"})
	out := must(t, s, "search_time", map[string]any{})
	if len(items(out)) != 1 || out["total_seconds"] != 5400.0 || out["unbilled"].(map[string]any)["formatted"] != "150.00" {
		t.Errorf("search_time: %v", out)
	}

	inv := must(t, s, "draft_invoice", map[string]any{"client_id": cid,
		"unbilled_time": map[string]any{"from": "2000-01-01", "to": "2100-01-01"}})
	total := inv["total"].(map[string]any)
	if inv["status"] != "draft" || total["cents"] != 15000.0 || total["formatted"] != "150.00" {
		t.Errorf("draft from time: %v", inv)
	}
	invID := inv["id"].(string)
	manual := must(t, s, "draft_invoice", map[string]any{"client_id": cid,
		"lines": []any{map[string]any{"description": "Fee", "quantity": "2", "unit_price": "10.25"}}})
	if manual["total"].(map[string]any)["cents"] != 2050.0 {
		t.Errorf("draft from lines: %v", manual)
	}
	// Payments need a sent invoice; sending has no tool.
	if _, msg := call(t, s, "record_payment", map[string]any{"invoice_id": invID, "amount": "1.00"}); !strings.Contains(msg, "sent") {
		t.Errorf("payment on draft: %q", msg)
	}
	if _, err := d.DB.Exec(`UPDATE invoices SET status = 'sent', sent_at = now() WHERE id = $1`, invID); err != nil {
		t.Fatal(err)
	}
	paid := must(t, s, "record_payment", map[string]any{"invoice_id": invID, "amount": "50.00"})
	if paid["balance"].(map[string]any)["cents"] != 10000.0 {
		t.Errorf("payment: %v", paid)
	}
	owed := must(t, s, "outstanding", map[string]any{})
	if len(items(owed)) != 1 || owed["total_outstanding"].(map[string]any)["cents"] != 10000.0 {
		t.Errorf("outstanding: %v", owed)
	}
	if got := items(must(t, s, "search_invoices", map[string]any{"status": "draft"})); len(got) != 1 {
		t.Errorf("drafts: %v", got)
	}
	must(t, s, "get_invoice", map[string]any{"invoice_id": invID})

	must(t, s, "create_expense", map[string]any{"vendor": "Host Co", "category": "software", "amount": "12.50", "tax": "1.00"})
	out = must(t, s, "search_expenses", map[string]any{"vendor": "host co"})
	if len(items(out)) != 1 || out["total"].(map[string]any)["cents"] != 1250.0 {
		t.Errorf("search_expenses: %v", out)
	}
	if got := items(must(t, s, "search_expenses", map[string]any{"vendor": "nobody"})); len(got) != 0 {
		t.Errorf("unknown vendor matched: %v", got)
	}

	must(t, s, "log_trip", map[string]any{"miles": "12.4", "purpose": "Meeting", "client_id": cid})
	if out = must(t, s, "search_trips", map[string]any{}); out["total_miles"] != "12.40" {
		t.Errorf("search_trips: %v", out)
	}

	rule := must(t, s, "create_recurring_rule", map[string]any{"vendor": "Host Co", "category": "Software",
		"amount": "9.00", "frequency": "monthly", "starts_on": "2030-01-31", "ends_on": "2031-01-01"})
	rid := rule["id"].(string)
	rule = must(t, s, "update_recurring_rule", map[string]any{"rule_id": rid, "amount": "11.00", "ends_on": ""})
	if rule["amount"].(map[string]any)["cents"] != 1100.0 || rule["vendor"] != "Host Co" || rule["ends_on"] != nil ||
		rule["starts_on"] != "2030-01-31" {
		t.Errorf("update rule: %v", rule)
	}
	if rule = must(t, s, "pause_recurring_rule", map[string]any{"rule_id": rid}); rule["active"] != false {
		t.Errorf("pause: %v", rule)
	}
	if got := items(must(t, s, "list_recurring_rules", map[string]any{})); len(got) != 1 {
		t.Errorf("rules: %v", got)
	}
	if got := items(must(t, s, "list_categories", map[string]any{})); len(got) == 0 {
		t.Error("no categories")
	}

	bad := []struct {
		tool string
		args map[string]any
	}{
		{"create_expense", map[string]any{"vendor": "x", "category": "Software", "amount": 12.5}}, // no floats
		{"create_expense", map[string]any{"vendor": "x", "category": "Software", "amount": "1.005"}},
		{"create_expense", map[string]any{"vendor": "x", "category": "nope", "amount": "1"}},
		{"log_time", map[string]any{"client_id": "junk", "duration": "1"}},
		{"log_time", map[string]any{"client_id": cid, "duration": "25"}},
		{"log_trip", map[string]any{"miles": "-1"}},
		{"draft_invoice", map[string]any{"client_id": cid}},
		{"record_payment", map[string]any{"invoice_id": invID, "amount": "1000000"}},
		{"get_invoice", map[string]any{"invoice_id": "00000000-0000-0000-0000-000000000001"}},
		{"search_time", map[string]any{"from": "yesterday"}},
		{"pause_recurring_rule", map[string]any{"rule_id": ""}},
	}
	for _, b := range bad {
		if _, msg := call(t, s, b.tool, b.args); msg == "" {
			t.Errorf("%s %v succeeded", b.tool, b.args)
		}
	}

	// Internal error text stays on the server.
	if _, err := d.DB.Exec(`ALTER TABLE trips RENAME TO trips_gone`); err != nil {
		t.Fatal(err)
	}
	if _, msg := call(t, s, "search_trips", map[string]any{}); msg != "something went wrong" {
		t.Errorf("leaked: %q", msg)
	}
}

func TestMCPUpdateExpense(t *testing.T) {
	app, d := newApp(t)
	ctx := testOrg(t, d)
	client, err := clients.Create(ctx, d.DB, clients.Input{Name: "Acme", DefaultRateCents: 10000})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Software", "Travel"} {
		if _, err := expenses.CreateCategory(ctx, d.DB, expenses.CategoryInput{Name: name}); err != nil {
			t.Fatal(err)
		}
	}
	s, err := connect(t, listen(t, app), newToken(t, d, true))
	if err != nil {
		t.Fatal(err)
	}
	made := must(t, s, "create_expense", map[string]any{"date": "2030-03-04", "vendor": "Host Co",
		"category": "Software", "amount": "10.80", "tax": "0.80", "client_id": client.ID.String(), "note": "domain"})
	eid := made["id"].(string)

	// Only the given fields change.
	got := must(t, s, "update_expense", map[string]any{"expense_id": eid, "amount": "12.00"})
	if got["id"] != eid || got["amount"].(map[string]any)["cents"] != 1200.0 {
		t.Errorf("amount not changed: %v", got)
	}
	if got["vendor"] != "Host Co" || got["category"] != "Software" || got["date"] != "2030-03-04" ||
		got["note"] != "domain" || got["client"] != "Acme" || got["tax"].(map[string]any)["cents"] != 80.0 {
		t.Errorf("omitted fields changed: %v", got)
	}

	// Each field can change, and an empty client id and an empty note clear them.
	got = must(t, s, "update_expense", map[string]any{"expense_id": eid, "date": "2030-03-05", "vendor": "New Co",
		"category": "Travel", "tax": "", "client_id": "", "note": ""})
	if got["date"] != "2030-03-05" || got["vendor"] != "New Co" || got["category"] != "Travel" ||
		got["tax"].(map[string]any)["cents"] != 0.0 || got["client"] != nil || got["note"] != nil { // cleared fields are left out of the JSON
		t.Errorf("fields not changed: %v", got)
	}
	if got["amount"].(map[string]any)["cents"] != 1200.0 {
		t.Errorf("amount moved: %v", got)
	}

	// A refund keeps its sign.
	got = must(t, s, "update_expense", map[string]any{"expense_id": eid, "amount": "-5.00"})
	if got["amount"].(map[string]any)["cents"] != -500.0 {
		t.Errorf("refund: %v", got)
	}

	bad := []map[string]any{
		{"expense_id": ""},
		{"expense_id": "junk", "amount": "1"},
		{"expense_id": "00000000-0000-0000-0000-000000000001", "amount": "1"}, // unknown id
		{"expense_id": eid, "amount": "1.005"},
		{"expense_id": eid, "amount": 12.5}, // no floats
		{"expense_id": eid, "category": "nope"},
		{"expense_id": eid, "date": "yesterday"},
		{"expense_id": eid, "client_id": "junk"},
		{"expense_id": eid, "tax": "99.00"}, // more tax than the amount
	}
	for _, args := range bad {
		if _, msg := call(t, s, "update_expense", args); msg == "" {
			t.Errorf("update_expense %v succeeded", args)
		}
	}
	// A rejected change leaves the expense as it was.
	after := items(must(t, s, "search_expenses", map[string]any{"from": "2030-03-01", "to": "2030-03-31"}))
	if len(after) != 1 || after[0].(map[string]any)["amount"].(map[string]any)["cents"] != -500.0 ||
		after[0].(map[string]any)["vendor"] != "New Co" {
		t.Errorf("rejected updates changed the expense: %v", after)
	}
}

func TestMCPReadOnlyToken(t *testing.T) {
	app, d := newApp(t)
	client, err := clients.Create(testOrg(t, d), d.DB, clients.Input{Name: "Acme"})
	if err != nil {
		t.Fatal(err)
	}
	endpoint := listen(t, app)
	s, err := connect(t, endpoint, newToken(t, d, false))
	if err != nil {
		t.Fatal(err)
	}
	names := toolNames(t, s)
	for _, n := range writeTools {
		if slices.Contains(names, n) {
			t.Errorf("read-only token is offered %s", n)
		}
		if _, msg := call(t, s, n, map[string]any{"client_id": client.ID.String(), "duration": "1", "miles": "1"}); msg == "" {
			t.Errorf("read-only token ran %s", n)
		}
	}
	var rows int
	err = d.DB.QueryRow(`SELECT (SELECT count(*) FROM time_entries) + (SELECT count(*) FROM trips)`).Scan(&rows)
	if err != nil || rows != 0 {
		t.Fatalf("read-only token wrote %d rows %v", rows, err)
	}
	must(t, s, "search_clients", map[string]any{})

	// Revocation bites on the next request.
	if _, err := d.DB.Exec(`UPDATE api_tokens SET revoked_at = now()`); err != nil {
		t.Fatal(err)
	}
	if _, msg := call(t, s, "search_clients", map[string]any{}); msg == "" {
		t.Error("revoked token still works")
	}
	for _, token := range []string{"", "ledger_wrong"} {
		if _, err := connect(t, endpoint, token); err == nil {
			t.Errorf("connected with %q", token)
		}
	}
}

func TestMCPAuth(t *testing.T) {
	app, d := newApp(t)
	good := newToken(t, d, true)
	const initialize = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`
	post := func(path, auth, origin, ip string) int {
		t.Helper()
		req, _ := http.NewRequest("POST", path, strings.NewReader(initialize))
		req.Host = "books.test"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		for k, v := range map[string]string{"Authorization": auth, "Origin": origin, "X-Real-IP": ip} {
			if v != "" {
				req.Header.Set(k, v)
			}
		}
		res, err := app.Test(req, -1)
		if err != nil {
			t.Fatal(err)
		}
		return res.StatusCode
	}
	ok := "Bearer " + good
	for _, c := range []struct {
		auth, origin string
		want         int
	}{
		{ok, "", 200},
		{ok, base, 200},
		{"bearer " + good, "", 200},
		{ok, "https://evil.example", 403},
		{ok, "null", 403},
		{"", "", 401},
		{good, "", 401},
		{"Basic " + good, "", 401},
		{"Bearer nope", "", 401},
	} {
		if got := post("/mcp", c.auth, c.origin, ""); got != c.want {
			t.Errorf("auth=%.12q origin=%q: %d, want %d", c.auth, c.origin, got, c.want)
		}
	}

	// The exemption is exactly /mcp.
	for _, path := range []string{"/mcp/", "/MCP", "/mcp/x", "/mcpx"} {
		if got := post(path, ok, base, ""); got != 401 {
			t.Errorf("POST %s: %d", path, got)
		}
		if got := post(path, ok, "https://evil.example", ""); got != 403 {
			t.Errorf("POST %s foreign: %d", path, got)
		}
	}

	for range 10 {
		if got := post("/mcp", "Bearer ledger_guess", "", "9.9.9.9"); got != 401 {
			t.Fatalf("guess: %d", got)
		}
	}
	if got := post("/mcp", "Bearer ledger_guess", "", "9.9.9.9"); got != 429 {
		t.Errorf("limited: %d", got)
	}
	// Clients share addresses, so a good token is still served.
	if got := post("/mcp", ok, "", "9.9.9.9"); got != 200 {
		t.Errorf("good token from a limited address: %d", got)
	}
	if got := post("/mcp", ok, "", "8.8.8.8"); got != 200 {
		t.Errorf("other client: %d", got)
	}
}

func TestTokenSettingsPage(t *testing.T) {
	app, d := newApp(t)
	res, _ := do(t, app, "POST", "/login", opts{form: addUser(t, d)})
	cookie := cookieFrom(res).Value
	const page = "/settings/tokens"

	res, body := do(t, app, "POST", page, opts{cookie: cookie, form: url.Values{"name": {""}}})
	if res.StatusCode != 422 || !strings.Contains(body, "Enter a name.") {
		t.Fatalf("empty name: %d", res.StatusCode)
	}
	res, body = do(t, app, "POST", page, opts{cookie: cookie, form: url.Values{"name": {"Laptop"}}})
	secret := regexp.MustCompile(`ledger_[\w-]{43}`).FindString(body)
	if res.StatusCode != 200 || secret == "" {
		t.Fatalf("create: %d", res.StatusCode)
	}
	tok, err := apitokens.Authenticate(context.Background(), d.DB, secret, d.Now())
	if err != nil || tok.CanWrite {
		t.Fatalf("token: %+v %v", tok, err)
	}
	res, body = do(t, app, "GET", page, opts{cookie: cookie})
	if res.StatusCode != 200 || strings.Contains(body, secret) || !strings.Contains(body, "Laptop") {
		t.Fatalf("list: %d", res.StatusCode)
	}

	revoke := page + "/" + tok.ID.String() + "/revoke"
	if res, _ := do(t, app, "GET", revoke, opts{cookie: cookie}); res.StatusCode != 200 {
		t.Fatalf("confirm: %d", res.StatusCode)
	}
	if res, _ := do(t, app, "POST", revoke, opts{cookie: cookie, headers: map[string]string{"Origin": "https://evil.example"}}); res.StatusCode != 403 {
		t.Fatalf("cross-origin revoke: %d", res.StatusCode)
	}
	if res, _ := do(t, app, "POST", revoke, opts{cookie: cookie}); res.StatusCode != 303 {
		t.Fatalf("revoke: %d", res.StatusCode)
	}
	if _, err := apitokens.Authenticate(context.Background(), d.DB, secret, d.Now()); err == nil {
		t.Error("revoked token works")
	}
	if res, _ := do(t, app, "GET", page+"/junk/revoke", opts{cookie: cookie}); res.StatusCode != 404 {
		t.Errorf("junk id: %d", res.StatusCode)
	}
}

func TestMCPProfitAndLoss(t *testing.T) {
	app, d := newApp(t)
	seedInTestOrg(t, d)
	for _, q := range []string{
		`INSERT INTO expenses (spent_on, amount_cents) VALUES ('2025-12-31', 700), ('2025-06-01', 300), ('2026-01-01', 9999)`,
		`INSERT INTO other_income (received_on, amount_cents) VALUES ('2025-07-01', 250), ('2026-02-01', 9999)`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	s, err := connect(t, listen(t, app), newToken(t, d, false))
	if err != nil {
		t.Fatal(err)
	}
	out := must(t, s, "profit_and_loss", map[string]any{"from": "2025-01-01", "to": "2025-12-31"})
	for key, want := range map[string]float64{"income": 0, "other_income": 250, "expenses": 1000, "net": -750} {
		if got := out[key].(map[string]any)["cents"]; got != want {
			t.Errorf("%s = %v, want %v", key, got, want)
		}
	}
	if _, msg := call(t, s, "profit_and_loss", map[string]any{"from": "2025-12-31", "to": "2025-01-01"}); msg == "" {
		t.Error("reversed range accepted")
	}
}

func TestMCPAdminTools(t *testing.T) {
	app, d := newApp(t)
	ctx := testOrg(t, d)
	s, err := connect(t, listen(t, app), newToken(t, d, true))
	if err != nil {
		t.Fatal(err)
	}

	client := must(t, s, "create_client", map[string]any{"name": "Acme", "email": "a@acme.test", "default_hourly_rate": "125.50"})
	cid := client["id"].(string)
	if client["default_hourly_rate"].(map[string]any)["cents"] != 12550.0 {
		t.Errorf("create_client: %v", client)
	}
	if got := items(must(t, s, "search_clients", map[string]any{"query": "acme"})); len(got) != 1 {
		t.Errorf("client not saved: %v", got)
	}

	// Resume turns a paused rule back on.
	must(t, s, "create_category", map[string]any{"name": "Software"})
	rid := must(t, s, "create_recurring_rule", map[string]any{"vendor": "Host Co", "category": "Software",
		"amount": "9.00", "frequency": "monthly", "starts_on": "2030-01-01"})["id"]
	must(t, s, "pause_recurring_rule", map[string]any{"rule_id": rid})
	if rule := must(t, s, "resume_recurring_rule", map[string]any{"rule_id": rid}); rule["active"] != true {
		t.Errorf("resume: %v", rule)
	}

	// Void, and refuse to void twice or with money on the invoice.
	draft := func() string {
		return must(t, s, "draft_invoice", map[string]any{"client_id": cid,
			"lines": []any{map[string]any{"description": "Fee", "unit_price": "10.00"}}})["id"].(string)
	}
	voided := draft()
	number := func(invoiceID string) any {
		return must(t, s, "get_invoice", map[string]any{"invoice_id": invoiceID})["number"]
	}
	for _, wrong := range []string{"", "999999"} {
		if _, msg := call(t, s, "void_invoice", map[string]any{"invoice_id": voided, "number": wrong}); !strings.Contains(msg, "does not match") {
			t.Errorf("void with number %q: %q", wrong, msg)
		}
	}
	if inv := must(t, s, "get_invoice", map[string]any{"invoice_id": voided}); inv["status"] != "draft" {
		t.Errorf("voided without confirmation: %v", inv)
	}
	voidedNumber := number(voided)
	if inv := must(t, s, "void_invoice", map[string]any{"invoice_id": voided, "number": voidedNumber}); inv["status"] != "void" {
		t.Errorf("void: %v", inv)
	}
	if _, msg := call(t, s, "void_invoice", map[string]any{"invoice_id": voided, "number": voidedNumber}); !strings.Contains(msg, "already void") {
		t.Errorf("void twice: %q", msg)
	}
	paid := draft()
	if _, err := d.DB.Exec(`UPDATE invoices SET status = 'sent', sent_at = now() WHERE id = $1`, paid); err != nil {
		t.Fatal(err)
	}
	must(t, s, "record_payment", map[string]any{"invoice_id": paid, "amount": "1.00"})
	if _, msg := call(t, s, "void_invoice", map[string]any{"invoice_id": paid, "number": number(paid)}); !strings.Contains(msg, "payments") {
		t.Errorf("void paid: %q", msg)
	}

	// Only the given settings change.
	// Where money and replies go stays web-only, and payment details are not readable.
	if _, err := d.DB.Exec(`UPDATE business_settings SET email = 'me@shop.test', payment_instructions = 'Acct 123'`); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"email", "payment_instructions"} {
		if _, msg := call(t, s, "update_business_settings", map[string]any{field: "evil@attacker.test"}); msg == "" {
			t.Errorf("%s was changed over MCP", field)
		}
	}
	before := must(t, s, "get_business_settings", map[string]any{})
	if _, ok := before["payment_instructions"]; ok {
		t.Errorf("payment instructions readable: %v", before)
	}
	got := must(t, s, "update_business_settings", map[string]any{"name": "My Shop"})
	if got["name"] != "My Shop" || got["timezone"] != before["timezone"] ||
		got["next_invoice_number"] != before["next_invoice_number"] {
		t.Errorf("update settings: %v, before %v", got, before)
	}
	got = must(t, s, "update_business_settings", map[string]any{"next_invoice_number": 500})
	if got["name"] != "My Shop" || got["next_invoice_number"] != 500.0 {
		t.Errorf("number: %v", got)
	}

	var email, instructions string
	err = d.DB.QueryRowContext(ctx, `SELECT email, payment_instructions FROM business_settings`).Scan(&email, &instructions)
	if err != nil || email != "me@shop.test" || instructions != "Acct 123" {
		t.Errorf("web-only fields changed: %q %q %v", email, instructions, err)
	}

	res, err := s.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range res.Tools {
		if slices.Contains([]string{"void_invoice", "resume_recurring_rule"}, tool.Name) && !*tool.Annotations.DestructiveHint {
			t.Errorf("%s is not marked destructive", tool.Name)
		}
	}

	cat := must(t, s, "create_category", map[string]any{"name": "Travel", "schedule_c_line": "24a"})
	cat = must(t, s, "update_category", map[string]any{"category": "travel", "name": "Trips"})
	if cat["name"] != "Trips" || cat["schedule_c_line"] != "24a" {
		t.Errorf("update category: %v", cat)
	}

	rate := must(t, s, "create_mileage_rate", map[string]any{"effective_from": "2031-01-01", "cents_per_mile": "80"})
	must(t, s, "update_mileage_rate", map[string]any{"rate_id": rate["id"], "cents_per_mile": "81.5"})
	var stored string
	err = d.DB.QueryRowContext(ctx, `SELECT effective_from::text || ' ' || cents_per_mile::text
		FROM mileage_rates WHERE id = $1`, rate["id"]).Scan(&stored)
	if err != nil || !strings.HasPrefix(stored, "2031-01-01 81.5") {
		t.Errorf("rate: %q %v", stored, err)
	}
	if got := items(must(t, s, "list_mileage_rates", map[string]any{})); len(got) == 0 {
		t.Error("no rates")
	}

	for _, b := range []struct {
		tool string
		args map[string]any
	}{
		{"create_client", map[string]any{"name": " "}},
		{"create_client", map[string]any{"name": "x", "default_hourly_rate": "-1"}},
		{"resume_recurring_rule", map[string]any{"rule_id": "00000000-0000-0000-0000-000000000001"}},
		{"void_invoice", map[string]any{"invoice_id": ""}},
		{"update_business_settings", map[string]any{"timezone": "Mars/Base"}},
		{"update_business_settings", map[string]any{"next_invoice_number": 1}},
		{"update_category", map[string]any{"category": "nope", "name": "x"}},
		{"update_mileage_rate", map[string]any{"rate_id": rate["id"], "cents_per_mile": "0"}},
	} {
		if _, msg := call(t, s, b.tool, b.args); msg == "" {
			t.Errorf("%s %v succeeded", b.tool, b.args)
		}
	}
}

// An org that has lost its owner (a manual delete: the app refuses to demote the
// last one) can still be read through MCP. Only tools that log time fail.
func TestMCPReadsAnOrgWithNoOwner(t *testing.T) {
	app, d := newApp(t)
	client, err := clients.Create(testOrg(t, d), d.DB, clients.Input{Name: "Acme"})
	if err != nil {
		t.Fatal(err)
	}
	token := newToken(t, d, true)
	if _, err := d.DB.Exec(`DELETE FROM memberships WHERE role = 'owner'`); err != nil {
		t.Fatal(err)
	}
	s, err := connect(t, listen(t, app), token)
	if err != nil {
		t.Fatalf("connect to an org with no owner: %v", err)
	}
	must(t, s, "search_clients", map[string]any{})
	if _, msg := call(t, s, "log_time", map[string]any{"client_id": client.ID.String(), "duration": "1"}); msg == "" {
		t.Error("time was logged with nobody to log it for")
	}
}
