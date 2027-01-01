package server_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/drkgrntt/appkit/usage"
	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"

	"ledger/internal/apitokens"
	"ledger/internal/demo"
	"ledger/internal/server/deps"
)

// stored returns the names counted and the whole table as text.
func stored(t *testing.T, d deps.Deps) (names []string, dump string) {
	t.Helper()
	if err := d.Usage.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	rows, err := d.DB.Query(`SELECT kind || ' ' || name, u::text FROM usage_counts u ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var name, row string
		if err := rows.Scan(&name, &row); err != nil {
			t.Fatal(err)
		}
		names = append(names, name)
		dump += row + "\n"
	}
	return names, dump
}

// ownerSetup is a signed-in owner of the test org, with an API token they made.
func ownerSetup(t *testing.T) (app *fiber.App, d deps.Deps, cookie, token string, org, user uuid.UUID) {
	t.Helper()
	app, d = newApp(t)
	res, _ := do(t, app, "POST", "/login", opts{form: addUser(t, d)})
	cookie = cookieFrom(res).Value
	org = ensureOrg(t, d)
	user, err := d.Auth.UserByEmail(context.Background(), "a@b.co")
	if err != nil {
		t.Fatal(err)
	}
	token, err = apitokens.Create(testOrg(t, d), d.DB, "mine", true)
	if err != nil {
		t.Fatal(err)
	}
	return app, d, cookie, token, org, user
}

func TestUsageStoresNoIDsQueriesOrRefusedRequests(t *testing.T) {
	app, d, cookie, token, org, user := ownerSetup(t)
	var record string
	if err := d.DB.QueryRow(`INSERT INTO clients (org_id, name) VALUES ($1, 'Acme') RETURNING id`, org).Scan(&record); err != nil {
		t.Fatal(err)
	}

	get := func(path, cookie string, want int) {
		t.Helper()
		res, _ := do(t, app, "GET", path, opts{cookie: cookie, headers: map[string]string{"User-Agent": "SecretBrowser", "X-Real-IP": "203.0.113.9", "CF-Connecting-IP": "203.0.113.9"}})
		if res.StatusCode != want {
			t.Fatalf("GET %s = %d, want %d", path, res.StatusCode, want)
		}
	}
	get("/?q=SecretQuery", cookie, 200)
	get("/clients/"+record, cookie, 200)
	get("/clients/"+record+"?from=SecretQuery", cookie, 200)
	get("/clients/"+uuid.NewString(), cookie, 404)
	get("/nothing/"+record, cookie, 404)
	get("/static/nothing.css", cookie, 404)
	get("/health", cookie, 200)
	get("/", "", 303)
	if status, _, _ := mcpSend(t, app, "ledger_wrong", toolCall("list_categories", `{}`)); status != 401 {
		t.Fatalf("bad token: %d", status)
	}
	mcpSend(t, app, token, toolCall("list_categories", `{}`))
	mcpSend(t, app, token, toolCall("SecretToolName", `{}`))
	if names, _ := stored(t, d); !slices.Equal(names, []string{"page GET /", "page GET /clients/:id", "tool list_categories"}) {
		t.Fatalf("stored %q", names)
	}
	_, dump := stored(t, d)
	for _, secret := range []string{record, "Secret", "203.0.113.9", "?"} {
		if strings.Contains(dump, secret) {
			t.Errorf("the table holds %q:\n%s", secret, dump)
		}
	}
	var n int
	if err := d.DB.QueryRow(`SELECT sum(count) FROM usage_counts WHERE org_id = $1 AND user_id = $2 AND name = 'GET /clients/:id'`, org, user).Scan(&n); err != nil || n != 2 {
		t.Errorf("detail page count %d, %v; want 2", n, err)
	}
}

func TestUsageReportShowsAnOwnerOnlyTheirOrg(t *testing.T) {
	app, d, _, token, org, _ := ownerSetup(t)
	other, err := d.Auth.CreateOrg(context.Background(), "Other Org")
	if err != nil {
		t.Fatal(err)
	}
	d.Usage.Add(usage.Who{Org: other}, usage.Page, "GET /bravo-only")
	d.Usage.Add(usage.Who{Org: org}, usage.Page, "GET /alpha-only")

	status, body, _ := mcpSend(t, app, token, toolCall("usage_report", `{"days":7,"by_day":true}`))
	if status != 200 || !strings.Contains(body, "GET /alpha-only") || strings.Contains(body, "bravo") {
		t.Fatalf("report %d: %s", status, body)
	}
	// A token with no known maker, and one whose maker is no longer an owner.
	nobody, err := apitokens.Create(testOrg(t, d), d.DB, "nobody", true)
	if err != nil {
		t.Fatal(err)
	}
	// As for a token made before makers were recorded.
	if _, err := d.DB.Exec(`UPDATE api_tokens SET created_by_user_id = NULL WHERE name = 'nobody'`); err != nil {
		t.Fatal(err)
	}
	refused := func(who, token string) {
		t.Helper()
		_, body, _ := mcpSend(t, app, token, toolCall("usage_report", `{}`))
		if strings.Contains(body, "alpha-only") || !strings.Contains(body, "Only an owner") {
			t.Errorf("%s: %s", who, body)
		}
	}
	refused("a token with no maker", nobody)
	if _, err := d.DB.Exec(`UPDATE memberships SET role = 'member' WHERE org_id = $1`, org); err != nil {
		t.Fatal(err)
	}
	refused("a member's token", token)
}

func TestUsageSkipsTheDemo(t *testing.T) {
	app, d := newApp(t)
	form := addUser(t, d)
	org := ensureOrg(t, d)
	// Move the test account into the demo org, under the demo org's fixed id.
	if _, err := d.DB.Exec(`INSERT INTO orgs (id, name) VALUES ($1, 'Demo')`, demo.OrgID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(`UPDATE memberships SET org_id = $1 WHERE org_id = $2`, demo.OrgID, org); err != nil {
		t.Fatal(err)
	}
	res, _ := do(t, app, "POST", "/login", opts{form: form})
	if res, _ := do(t, app, "GET", "/clients", opts{cookie: cookieFrom(res).Value}); res.StatusCode != 200 {
		t.Fatalf("GET /clients: %d", res.StatusCode)
	}
	if names, _ := stored(t, d); len(names) != 0 {
		t.Fatalf("the demo was counted: %q", names)
	}
}
