package server_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"

	"ledger/internal/apitokens"
	"ledger/internal/auth"
	"ledger/internal/demo"
	"ledger/internal/server/deps"
)

// addOAuthUser makes someone who can connect an app, and returns the login form.
func addOAuthUser(t *testing.T, d deps.Deps) url.Values {
	t.Helper()
	return addUser(t, d)
}

const claudeCallback = "https://claude.ai/api/mcp/auth_callback"

// oauthClient drives the flow the way a connector does.
type oauthClient struct {
	t   *testing.T
	app *fiber.App
	id  string
}

type oauthTokens struct {
	access, refresh string
}

func send(t *testing.T, app *fiber.App, method, path, contentType, body string, headers map[string]string) (*http.Response, string) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := app.Test(req, -1)
	if err != nil {
		t.Fatal(err)
	}
	out, _ := io.ReadAll(res.Body)
	return res, string(out)
}

// newOAuthClient registers, with no cookie and no Origin.
func newOAuthClient(t *testing.T, app *fiber.App) oauthClient {
	t.Helper()
	res, body := send(t, app, "POST", "/oauth/register", "application/json",
		`{"client_name":"Claude","redirect_uris":["`+claudeCallback+`"],"token_endpoint_auth_method":"none"}`, nil)
	var out struct {
		ID string `json:"client_id"`
	}
	if res.StatusCode != 201 || json.Unmarshal([]byte(body), &out) != nil || out.ID == "" {
		t.Fatalf("register: %d %s", res.StatusCode, body)
	}
	return oauthClient{t, app, out.ID}
}

// request is an authorization request and the verifier that goes with it.
func (c oauthClient) request() (url.Values, string) {
	verifier := strings.Repeat(uuid.NewString(), 2)[:50]
	sum := sha256.Sum256([]byte(verifier))
	return url.Values{
		"response_type": {"code"}, "client_id": {c.id}, "redirect_uri": {claudeCallback},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"},
		"state": {"s1"}, "resource": {base + "/mcp"},
	}, verifier
}

// allow presses Allow and returns the status and the code, if any.
func (c oauthClient) allow(cookie string, org uuid.UUID, write bool) (int, url.Values, string) {
	c.t.Helper()
	form, verifier := c.request()
	form.Set("decision", "allow")
	if org != uuid.Nil {
		form.Set("org_id", org.String())
	}
	if write {
		form.Set("allow_write", "1")
	}
	res, _ := do(c.t, c.app, "POST", "/oauth/authorize", opts{cookie: cookie, form: form})
	to, err := url.Parse(res.Header.Get("Location"))
	if err != nil {
		c.t.Fatal(err)
	}
	return res.StatusCode, to.Query(), verifier
}

// token posts to the token endpoint, as the client's server does.
func (c oauthClient) token(form url.Values) (int, oauthTokens, string) {
	c.t.Helper()
	form.Set("client_id", c.id)
	res, body := send(c.t, c.app, "POST", "/oauth/token", "application/x-www-form-urlencoded", form.Encode(), nil)
	var out struct {
		Access  string `json:"access_token"`
		Refresh string `json:"refresh_token"`
		Error   string `json:"error"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		c.t.Fatalf("token: %d %s", res.StatusCode, body)
	}
	return res.StatusCode, oauthTokens{out.Access, out.Refresh}, out.Error
}

func (c oauthClient) connect(cookie string, org uuid.UUID, write bool) oauthTokens {
	c.t.Helper()
	status, q, verifier := c.allow(cookie, org, write)
	if status != 303 || q.Get("code") == "" || q.Get("state") != "s1" || q.Get("iss") != base {
		c.t.Fatalf("allow: %d %v", status, q)
	}
	status, tokens, code := c.token(url.Values{"grant_type": {"authorization_code"}, "code": {q.Get("code")},
		"redirect_uri": {claudeCallback}, "code_verifier": {verifier}, "resource": {base + "/mcp"}})
	if status != 200 {
		c.t.Fatalf("exchange: %d %s", status, code)
	}
	return tokens
}

func (c oauthClient) refresh(refresh string) (int, oauthTokens, string) {
	c.t.Helper()
	return c.token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}})
}

// mcpSend makes one MCP call with token.
func mcpSend(t *testing.T, app *fiber.App, token, body string) (int, string, string) {
	t.Helper()
	headers := map[string]string{"Accept": "application/json, text/event-stream"}
	if token != "" {
		headers["Authorization"] = "Bearer " + token
	}
	res, out := send(t, app, "POST", "/mcp", "application/json", body, headers)
	return res.StatusCode, out, res.Header.Get("WWW-Authenticate")
}

const toolList = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`

func toolCall(name, args string) string {
	return `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"` + name + `","arguments":` + args + `}}`
}

// ended checks a connection is over: neither token works.
func (c oauthClient) ended(how string, tokens oauthTokens) {
	c.t.Helper()
	if status, _, _ := mcpSend(c.t, c.app, tokens.access, toolList); status != 401 {
		c.t.Errorf("%s: the access token still answers %d", how, status)
	}
	if status, _, code := c.refresh(tokens.refresh); status != 400 || code != "invalid_grant" {
		c.t.Errorf("%s: refresh %d %s", how, status, code)
	}
}

// Everything a connector reaches before it has a token is reachable signed out,
// and from a server that sends no cookie or Origin.
func TestOAuthIsReachableSignedOut(t *testing.T) {
	app, d := newApp(t)
	for _, path := range []string{"/.well-known/oauth-protected-resource", "/.well-known/oauth-protected-resource/mcp", "/.well-known/oauth-authorization-server"} {
		res, body := do(t, app, "GET", path, opts{})
		if res.StatusCode != 200 || !strings.Contains(body, base) {
			t.Errorf("%s: %d %s", path, res.StatusCode, body)
		}
	}
	for _, path := range []string{"/.well-known/openid-configuration", "/.well-known/oauth-authorization-server/mcp"} {
		if res, _ := do(t, app, "GET", path, opts{}); res.StatusCode != 404 {
			t.Errorf("%s: %d", path, res.StatusCode)
		}
	}
	client := newOAuthClient(t, app)
	if status, _, code := client.refresh("nope"); status != 400 || code != "invalid_grant" {
		t.Errorf("token endpoint: %d %s", status, code)
	}
	status, _, challenge := mcpSend(t, app, "", toolList)
	if status != 401 || challenge != `Bearer resource_metadata="`+base+`/.well-known/oauth-protected-resource/mcp"` {
		t.Errorf("/mcp challenge: %d %q", status, challenge)
	}
	for _, path := range []string{"/mcp/", "/MCP", "/oauth/token/"} {
		if res, _ := send(t, app, "POST", path, "application/json", toolList, map[string]string{"Origin": base}); res.StatusCode == 200 || res.StatusCode == 400 {
			t.Errorf("%s matched: %d", path, res.StatusCode)
		}
	}

	// Signed out, the consent page goes to log in and comes back.
	form := addOAuthUser(t, d)
	request, _ := client.request()
	res, _ := do(t, app, "GET", "/oauth/authorize?"+request.Encode(), opts{})
	if res.StatusCode != 303 || res.Header.Get("Location") != "/login" {
		t.Fatalf("authorize signed out: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	held := res.Cookies()[0]
	res, _ = do(t, app, "POST", "/login", opts{form: form, headers: map[string]string{"Cookie": held.Name + "=" + held.Value}})
	back := res.Header.Get("Location")
	if res.StatusCode != 303 || !strings.HasPrefix(back, "/oauth/authorize?") {
		t.Fatalf("after log in: %d %s", res.StatusCode, back)
	}
	res, body := do(t, app, "GET", back, opts{cookie: cookieFrom(res).Value})
	if res.StatusCode != 200 || !strings.Contains(body, "Allow changes") || !strings.Contains(body, "claude.ai") {
		t.Fatalf("consent: %d %s", res.StatusCode, body)
	}
	if !strings.Contains(res.Header.Get("Content-Security-Policy"), "form-action 'self' https://claude.ai;") {
		t.Errorf("CSP: %s", res.Header.Get("Content-Security-Policy"))
	}
	checkNoInline(t, "/oauth/authorize", body)
	// Pressing Allow signed out, or from another site's page, does nothing.
	request.Set("decision", "allow")
	if res, _ := do(t, app, "POST", "/oauth/authorize", opts{form: request}); res.StatusCode != 401 {
		t.Errorf("signed-out consent: %d", res.StatusCode)
	}
	if res, _ := do(t, app, "POST", "/oauth/authorize", opts{form: request, headers: map[string]string{"Origin": "https://evil.example"}}); res.StatusCode != 403 {
		t.Errorf("cross-site consent: %d", res.StatusCode)
	}
}

type oauthFixture struct {
	app    *fiber.App
	d      deps.Deps
	cookie string
	ctx    context.Context
}

func setup(t *testing.T) oauthFixture {
	t.Helper()
	app, d := newApp(t)
	res, _ := do(t, app, "POST", "/login", opts{form: addUser(t, d)})
	return oauthFixture{app, d, cookieFrom(res).Value, testOrg(t, d)}
}

func TestOAuthFlowOverMCP(t *testing.T) {
	f := setup(t)
	org := ensureOrg(t, f.d)
	client := newOAuthClient(t, f.app)

	read := client.connect(f.cookie, org, false)
	if status, body, _ := mcpSend(t, f.app, read.access, toolList); status != 200 || !strings.Contains(body, "search_clients") || strings.Contains(body, "log_time") {
		t.Errorf("read-only tools: %d %s", status, body)
	}
	status, next, code := client.refresh(read.refresh)
	if status != 200 {
		t.Fatalf("refresh: %d %s", status, code)
	}
	if status, _, _ := mcpSend(t, f.app, next.access, toolList); status != 200 {
		t.Errorf("after refresh: %d", status)
	}
	write := client.connect(f.cookie, org, true)
	if _, body, _ := mcpSend(t, f.app, write.access, toolList); !strings.Contains(body, "log_time") {
		t.Errorf("write tools: %s", body)
	}
	if status, _, challenge := mcpSend(t, f.app, "ledgerat_unknown", toolList); status != 401 || !strings.Contains(challenge, `error="invalid_token"`) {
		t.Errorf("unknown token: %d %q", status, challenge)
	}

	// API tokens work as before.
	token, err := apitokens.Create(f.ctx, f.d.DB, "script", false)
	if err != nil {
		t.Fatal(err)
	}
	if status, body, _ := mcpSend(t, f.app, token, toolList); status != 200 || !strings.Contains(body, "search_clients") {
		t.Errorf("API token: %d %s", status, body)
	}
}

// A connection reaches the org picked on the consent page and no other, and
// time it logs is whoever allowed it, not the org's oldest owner.
func TestOAuthReachesOnlyItsOrg(t *testing.T) {
	f := setup(t)
	org := ensureOrg(t, f.d)
	other, err := f.d.Auth.CreateOrg(context.Background(), "Other Org")
	if err != nil {
		t.Fatal(err)
	}
	var theirs, mine string
	if err := f.d.DB.QueryRow(`INSERT INTO clients (org_id, name) VALUES ($1, 'Other org secret') RETURNING id`, other).Scan(&theirs); err != nil {
		t.Fatal(err)
	}
	if err := f.d.DB.QueryRow(`INSERT INTO clients (org_id, name) VALUES ($1, 'Mine') RETURNING id`, org).Scan(&mine); err != nil {
		t.Fatal(err)
	}
	if _, err := f.d.Auth.CreateUserInOrg(context.Background(), "second@b.co", "password123", org, auth.RoleOwner); err != nil {
		t.Fatal(err)
	}
	client := newOAuthClient(t, f.app)
	tokens := client.connect(sessionFor(t, f.app, "second@b.co", "password123"), org, true)
	if _, body, _ := mcpSend(t, f.app, tokens.access, toolCall("search_clients", `{}`)); strings.Contains(body, "Other org secret") || !strings.Contains(body, "Mine") {
		t.Errorf("clients: %s", body)
	}
	mcpSend(t, f.app, tokens.access, toolCall("log_time", `{"client_id":"`+theirs+`","duration":"1"}`))
	var n int
	if err := f.d.DB.QueryRow(`SELECT count(*) FROM time_entries`).Scan(&n); err != nil || n != 0 {
		t.Errorf("time logged to another org's client: %d %v", n, err)
	}
	if status, _, _ := client.allow(f.cookie, other, false); status != 403 {
		t.Errorf("connected to another org: %d", status)
	}
	mcpSend(t, f.app, tokens.access, toolCall("log_time", `{"client_id":"`+mine+`","duration":"1"}`))
	var by string
	if err := f.d.DB.QueryRow(`SELECT u.email FROM time_entries e JOIN users u ON u.id = e.user_id WHERE e.org_id = $1`, org).Scan(&by); err != nil || by != "second@b.co" {
		t.Errorf("time credited to %q: %v", by, err)
	}
}

// Rule 5: Disconnect can't reach another org's connection.
func TestOAuthSettingsAndDisconnect(t *testing.T) {
	f := setup(t)
	org := ensureOrg(t, f.d)
	client := newOAuthClient(t, f.app)
	mine := client.connect(f.cookie, org, false)

	otherOrg, err := f.d.Auth.CreateOrg(context.Background(), "Other Org")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.d.Auth.CreateUserInOrg(context.Background(), "b@b.co", "password123", otherOrg, auth.RoleOwner); err != nil {
		t.Fatal(err)
	}
	theirCookie := sessionFor(t, f.app, "b@b.co", "password123")
	theirs := client.connect(theirCookie, otherOrg, false)

	_, page := do(t, f.app, "GET", "/settings", opts{cookie: f.cookie})
	if !strings.Contains(page, base+"/mcp") || !strings.Contains(page, "claude.ai") || !strings.Contains(page, "a@b.co") || strings.Contains(page, "b@b.co<") {
		t.Errorf("settings: %s", page)
	}
	checkNoInline(t, "/settings", page)
	var id, theirID string
	if err := f.d.DB.QueryRow(`SELECT id FROM oauth_grants WHERE org_id = $1`, org).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if err := f.d.DB.QueryRow(`SELECT id FROM oauth_grants WHERE org_id = $1`, otherOrg).Scan(&theirID); err != nil {
		t.Fatal(err)
	}
	path := func(id string) string { return "/settings/connected-apps/" + id + "/revoke" }
	if got := status(t, f.app, "POST", path(theirID), opts{cookie: f.cookie, form: url.Values{}}); got != 404 {
		t.Errorf("another org's connection: %d", got)
	}
	if got, _, _ := mcpSend(t, f.app, theirs.access, toolList); got != 200 {
		t.Errorf("another org's connection was ended: %d", got)
	}
	if got := status(t, f.app, "POST", path(id), opts{form: url.Values{}}); got != 401 {
		t.Errorf("signed out: %d", got)
	}
	// A member can't disconnect.
	if _, err := f.d.Auth.CreateUserInOrg(context.Background(), "m@b.co", "password123", org, auth.RoleMember); err != nil {
		t.Fatal(err)
	}
	member := sessionFor(t, f.app, "m@b.co", "password123")
	if got := status(t, f.app, "POST", path(id), opts{cookie: member, form: url.Values{}}); got != 403 {
		t.Errorf("member: %d", got)
	}
	if got, _, _ := client.allow(member, org, false); got != 403 {
		t.Errorf("a member connected an app: %d", got)
	}
	if got, _, _ := mcpSend(t, f.app, mine.access, toolList); got != 200 {
		t.Fatalf("a refused disconnect worked: %d", got)
	}
	if got := status(t, f.app, "POST", path(id), opts{cookie: f.cookie, form: url.Values{}}); got != 303 {
		t.Fatalf("disconnect: %d", got)
	}
	client.ended("disconnect", mine)
}

func TestOAuthRefusesTheDemoAccount(t *testing.T) {
	app, d := newApp(t)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := d.DB.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO users (id, email, password_hash) VALUES ($1, 'demo@example.com', '!')`, demo.UserID)
	exec(`INSERT INTO orgs (id, name) VALUES ($1, 'Demo')`, demo.OrgID)
	exec(`INSERT INTO memberships (user_id, org_id, role) VALUES ($1, $2, 'owner')`, demo.UserID, demo.OrgID)
	if err := d.Auth.SetPassword(context.Background(), "demo@example.com", "password123"); err != nil {
		t.Fatal(err)
	}
	cookie := sessionFor(t, app, "demo@example.com", "password123")
	client := newOAuthClient(t, app)
	request, _ := client.request()
	res, page := do(t, app, "GET", "/oauth/authorize?"+request.Encode(), opts{cookie: cookie})
	if res.StatusCode != 403 || strings.Contains(page, `value="allow"`) {
		t.Errorf("consent page: %d", res.StatusCode)
	}
	if got, _, _ := client.allow(cookie, demo.OrgID, true); got != 403 {
		t.Errorf("allow: %d", got)
	}
	if _, page := do(t, app, "GET", "/settings", opts{cookie: cookie}); strings.Contains(page, "Connected apps") {
		t.Error("the demo account is offered connected apps")
	}
}

func TestWhatEndsAnOAuthConnection(t *testing.T) {
	ctx := context.Background()
	// start connects a@b.co, an owner, in an org with a second owner.
	start := func(t *testing.T) (*linkBox, deps.Deps, oauthClient, oauthTokens, string, uuid.UUID, uuid.UUID) {
		app, d, box := recovery(t, true)
		email := addUser(t, d).Get("email")
		org := ensureOrg(t, d)
		if _, err := d.Auth.CreateUserInOrg(ctx, "second@b.co", "password123", org, auth.RoleOwner); err != nil {
			t.Fatal(err)
		}
		user, err := d.Auth.UserByEmail(ctx, email)
		if err != nil {
			t.Fatal(err)
		}
		cookie := sessionFor(t, app, email, "password123")
		client := newOAuthClient(t, app)
		tokens := client.connect(cookie, org, true)
		box.mails(d)
		return box, d, client, tokens, cookie, org, user
	}
	must := func(t *testing.T, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	t.Run("password change", func(t *testing.T) {
		_, _, client, tokens, cookie, _, _ := start(t)
		if got := status(t, client.app, "POST", "/account", opts{cookie: cookie, form: accountForm("password123", "new-password-1", "new-password-1")}); got != 200 {
			t.Fatalf("change: %d", got)
		}
		client.ended("password change", tokens)
	})
	t.Run("forgotten password", func(t *testing.T) {
		box, d, client, tokens, _, _, _ := start(t)
		do(t, client.app, "POST", "/forgot-password", opts{form: url.Values{"email": {"a@b.co"}}})
		token := tokenFor(t, box.mails(d)[0], "/reset-password")
		if got := status(t, client.app, "POST", "/reset-password", opts{form: newPassword(token, "new-password-1")}); got != 200 {
			t.Fatalf("reset: %d", got)
		}
		client.ended("reset", tokens)
	})
	t.Run("password set by command", func(t *testing.T) {
		_, d, client, tokens, _, _, _ := start(t)
		must(t, d.Auth.SetPassword(ctx, "a@b.co", "operator-password"))
		client.ended("command line reset", tokens)
	})
	t.Run("sign out everywhere", func(t *testing.T) {
		_, _, client, tokens, cookie, _, _ := start(t)
		if got := status(t, client.app, "POST", "/settings/sign-out-everywhere", opts{cookie: cookie, form: url.Values{}}); got != 303 {
			t.Fatalf("sign out: %d", got)
		}
		client.ended("sign out everywhere", tokens)
	})
	t.Run("removed from the org", func(t *testing.T) {
		_, d, client, tokens, _, org, user := start(t)
		_, err := d.Auth.RemoveMemberByOperator(ctx, org, user, d.Now())
		must(t, err)
		client.ended("removal", tokens)
	})
	t.Run("demoted", func(t *testing.T) {
		_, d, client, tokens, _, org, user := start(t)
		other, err := d.Auth.UserByEmail(ctx, "second@b.co")
		must(t, err)
		must(t, d.Auth.ChangeMemberRole(ctx, other, org, user, auth.RoleMember))
		client.ended("demotion", tokens)
		// Being made an owner again does not bring it back.
		must(t, d.Auth.ChangeMemberRole(ctx, other, org, user, auth.RoleOwner))
		client.ended("promotion after demotion", tokens)
	})
	t.Run("logging out does not", func(t *testing.T) {
		_, _, client, tokens, cookie, _, _ := start(t)
		do(t, client.app, "POST", "/logout", opts{cookie: cookie, form: url.Values{}})
		if got, _, _ := mcpSend(t, client.app, tokens.access, toolList); got != 200 {
			t.Errorf("after logout: %d", got)
		}
	})
}
