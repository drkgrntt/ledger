package server_test

import (
	"context"
	"net/url"
	"strings"
	"testing"

	"github.com/drkgrntt/appkit/mcpauth"
	"github.com/google/uuid"

	"ledger/internal/apitokens"
	"ledger/internal/auth"
)

// Each org has its own connector address, which takes that org's sign-ins and
// API tokens and no others. /mcp takes them all, as before.
func TestAnOrgsOwnAddress(t *testing.T) {
	f := setup(t)
	org := ensureOrg(t, f.d)
	other, err := f.d.Auth.CreateOrg(context.Background(), "Other Org")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.d.Auth.CreateUserInOrg(context.Background(), "b@b.co", "password123", other, auth.RoleOwner); err != nil {
		t.Fatal(err)
	}
	call := func(method, path, token string, headers map[string]string) (int, string, string) {
		t.Helper()
		h := map[string]string{"Accept": "application/json, text/event-stream"}
		for k, v := range headers {
			h[k] = v
		}
		if token != "" {
			h["Authorization"] = "Bearer " + token
		}
		res, body := send(t, f.app, method, path, "application/json", toolList, h)
		return res.StatusCode, body, res.Header.Get("WWW-Authenticate")
	}
	mine, theirs := mcpauth.OrgPath(org), mcpauth.OrgPath(other)
	metadata := base + "/.well-known/oauth-protected-resource"

	// Signing in for the org's address, with no org_id: the address says it.
	client := newOAuthClient(t, f.app)
	request, verifier := client.request()
	request.Set("resource", base+mine)
	res, page := do(t, f.app, "GET", "/oauth/authorize?"+request.Encode(), opts{cookie: f.cookie})
	if res.StatusCode != 200 || strings.Contains(page, "<select") {
		t.Fatalf("consent page: %d %s", res.StatusCode, page)
	}
	request.Set("decision", "allow")
	res, _ = do(t, f.app, "POST", "/oauth/authorize", opts{cookie: f.cookie, form: request})
	to, err := url.Parse(res.Header.Get("Location"))
	if err != nil || res.StatusCode != 303 {
		t.Fatalf("allow: %d %v", res.StatusCode, err)
	}
	status, oauthToken, code := client.token(url.Values{"grant_type": {"authorization_code"}, "code": {to.Query().Get("code")},
		"redirect_uri": {claudeCallback}, "code_verifier": {verifier}, "resource": {base + mine}})
	if status != 200 {
		t.Fatalf("exchange: %d %s", status, code)
	}
	apiToken, err := apitokens.Create(f.ctx, f.d.DB, "script", false)
	if err != nil {
		t.Fatal(err)
	}

	for name, token := range map[string]string{"sign-in": oauthToken.access, "API token": apiToken} {
		for _, path := range []string{"/mcp", mine} {
			if status, body, _ := call("POST", path, token, nil); status != 200 || !strings.Contains(body, "search_clients") {
				t.Errorf("%s at %s: %d %s", name, path, status, body)
			}
		}
		want := `Bearer resource_metadata="` + metadata + theirs + `", error="invalid_token"`
		for _, method := range []string{"GET", "POST", "DELETE"} {
			if status, body, challenge := call(method, theirs, token, nil); status != 401 || challenge != want || strings.Contains(body, "search_clients") {
				t.Errorf("%s at another org's address, %s: %d %q", name, method, status, challenge)
			}
		}
		if status, _, _ := call("POST", mine, token, map[string]string{"Origin": "https://evil.example"}); status != 403 {
			t.Errorf("%s from another site: %d", name, status)
		}
	}

	// Signed out: a 401 that names the address's own metadata, whether or not
	// the org exists, and metadata that says nothing about it.
	for _, path := range []string{mine, mcpauth.OrgPath(uuid.New())} {
		for _, method := range []string{"GET", "POST", "DELETE"} {
			if status, _, challenge := call(method, path, "", nil); status != 401 || challenge != `Bearer resource_metadata="`+metadata+path+`"` {
				t.Errorf("%s %s without a token: %d %q", method, path, status, challenge)
			}
		}
		res, body := do(t, f.app, "GET", "/.well-known/oauth-protected-resource"+path, opts{})
		if res.StatusCode != 200 || !strings.Contains(body, `"resource":"`+base+path+`"`) {
			t.Errorf("metadata: %d %s", res.StatusCode, body)
		}
	}
	// No other spelling is let past the session and same-origin checks.
	for _, path := range []string{mine + "/", "/mcp/o/x", "/mcp/o/" + strings.ToUpper(org.String()), "/MCP/o/" + org.String()} {
		if status, body, _ := call("POST", path, apiToken, map[string]string{"Origin": base}); status == 200 || strings.Contains(body, "search_clients") {
			t.Errorf("%s answered %d", path, status)
		}
	}

	// Signing in can't reach an org the user doesn't own.
	request, _ = client.request()
	request.Set("resource", base+theirs)
	res, page = do(t, f.app, "GET", "/oauth/authorize?"+request.Encode(), opts{cookie: f.cookie})
	if res.StatusCode != 403 || strings.Contains(page, "Other Org") || strings.Contains(page, `value="allow"`) {
		t.Errorf("consent for another org: %d %s", res.StatusCode, page)
	}
	request.Set("decision", "allow")
	for _, sent := range []string{"", org.String(), other.String()} {
		request.Del("org_id")
		if sent != "" {
			request.Set("org_id", sent)
		}
		if res, _ := do(t, f.app, "POST", "/oauth/authorize", opts{cookie: f.cookie, form: request}); res.StatusCode != 403 {
			t.Errorf("allow for another org with org_id %q: %d", sent, res.StatusCode)
		}
	}

	// Tool calls there are counted like any other, by tool name.
	mcpSend(t, f.app, apiToken, toolCall("search_clients", `{}`))
	res, out := send(t, f.app, "POST", mine, "application/json", toolCall("search_clients", `{}`),
		map[string]string{"Accept": "application/json, text/event-stream", "Authorization": "Bearer " + apiToken})
	if res.StatusCode != 200 {
		t.Fatalf("tool call: %d %s", res.StatusCode, out)
	}
	if err := f.d.Usage.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	var calls, paths int
	if err := f.d.DB.QueryRow(`SELECT coalesce(sum(count) FILTER (WHERE name = 'search_clients'), 0),
		count(*) FILTER (WHERE name LIKE '%/mcp%') FROM usage_counts WHERE org_id = $1`, org).Scan(&calls, &paths); err != nil {
		t.Fatal(err)
	}
	if calls != 2 || paths != 0 {
		t.Errorf("counted %d tool calls and %d MCP paths", calls, paths)
	}

	_, settings := do(t, f.app, "GET", "/settings", opts{cookie: f.cookie})
	if !strings.Contains(settings, "<code>"+base+mine+"</code>") || !strings.Contains(settings, "Each organization has its own address") {
		t.Errorf("settings: %s", settings)
	}
}
