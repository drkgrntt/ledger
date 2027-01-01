package server_test

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"

	"ledger/internal/auth"
	"ledger/internal/orgctx"
	"ledger/internal/server"
	"ledger/internal/server/deps"
	"ledger/internal/server/middleware"
	"ledger/internal/testutil"
)

const base = "https://books.test"

func newApp(t *testing.T) (*fiber.App, deps.Deps) {
	t.Helper()
	d := deps.New(testutil.NewDB(t), true)
	app, err := server.New(d, base)
	if err != nil {
		t.Fatal(err)
	}
	return app, d
}

type opts struct {
	form    url.Values
	headers map[string]string
	cookie  string
}

func do(t *testing.T, app *fiber.App, method, path string, o opts) (*http.Response, string) {
	t.Helper()
	var body io.Reader
	if o.form != nil {
		body = strings.NewReader(o.form.Encode())
	}
	req := httptest.NewRequest(method, path, body)
	if o.form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if method != "GET" && method != "HEAD" {
		req.Header.Set("Origin", base)
	}
	for k, v := range o.headers {
		if v == "" {
			req.Header.Del(k)
		} else {
			req.Header.Set(k, v)
		}
	}
	if o.cookie != "" {
		req.AddCookie(&http.Cookie{Name: middleware.CookieName, Value: o.cookie})
	}
	res, err := app.Test(req, -1)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	return res, string(b)
}

func cookieFrom(res *http.Response) *http.Cookie {
	for _, c := range res.Cookies() {
		if c.Name == middleware.CookieName {
			return c
		}
	}
	return nil
}

// addLogin makes the account a@b.co with no org.
func addLogin(t *testing.T, d deps.Deps) url.Values {
	t.Helper()
	if _, err := d.Auth.CreateUser(context.Background(), "a@b.co", "password123"); err != nil {
		t.Fatal(err)
	}
	return url.Values{"email": {"a@b.co"}, "password": {"password123"}}
}

// addUser makes a@b.co the owner of a new org, and returns the login form. The
// org is the one testOrg returns.
func addUser(t *testing.T, d deps.Deps) url.Values {
	t.Helper()
	ctx := context.Background()
	form := addLogin(t, d)
	org := ensureOrg(t, d)
	user, err := d.Auth.UserByEmail(ctx, "a@b.co")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Auth.AddMember(ctx, user, org, auth.RoleOwner); err != nil {
		t.Fatal(err)
	}
	return form
}

// ensureOrg returns the test org, making it the first time.
func ensureOrg(t *testing.T, d deps.Deps) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	err := d.DB.QueryRow(`SELECT id FROM orgs WHERE name = 'Test Org'`).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		id, err = d.Auth.CreateOrg(context.Background(), "Test Org")
	}
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// ensureOwner gives the test org an owner if it has none. MCP writes that need a
// person (time) go to the org's oldest owner.
func ensureOwner(t *testing.T, d deps.Deps) {
	t.Helper()
	ctx := context.Background()
	org := ensureOrg(t, d)
	if _, err := d.Auth.OldestOwner(ctx, org); err == nil {
		return
	}
	user, err := d.Auth.CreateUser(ctx, "owner@test.co", "password123")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Auth.AddMember(ctx, user, org, auth.RoleOwner); err != nil {
		t.Fatal(err)
	}
}

// seedInTestOrg lets a test seed rows with raw SQL that leaves out org_id: they
// land in the test org. Only for tests that are not about tenancy.
func seedInTestOrg(t *testing.T, d deps.Deps) {
	t.Helper()
	ensureOwner(t, d)
	org := ensureOrg(t, d)
	owner, err := d.Auth.OldestOwner(context.Background(), org)
	if err != nil {
		t.Fatal(err)
	}
	testutil.DefaultToOrg(t, d.DB, org, owner)
}

// testOrg is the test org as a context, for calling services directly. It works
// as the org's first owner when there is one.
func testOrg(t *testing.T, d deps.Deps) context.Context {
	t.Helper()
	org := ensureOrg(t, d)
	ctx := orgctx.With(context.Background(), org)
	if owner, err := d.Auth.OldestOwner(ctx, org); err == nil {
		ctx = orgctx.WithUser(ctx, owner)
	}
	return ctx
}

var param = regexp.MustCompile(`:[^/.\-]+\??|\*|\+`)

// unprotected lists routes that answer a signed-out request with anything but
// 401 or a redirect to /login. The allowlist is repeated here on purpose, so
// widening it in the middleware alone fails the test.
func unprotected(t *testing.T, app *fiber.App) (bad []string, checked int) {
	t.Helper()
	for _, r := range app.GetRoutes(true) {
		if r.Path == "/login" || r.Path == "/health" || r.Path == "/request-access" || strings.HasPrefix(r.Path, "/static/") {
			continue
		}
		switch r.Path { // forgot password, the emailed links and invites are used signed out
		case "/forgot-password", "/reset-password", "/confirm-email", "/account-link.js", "/accept-invite":
			continue
		}
		switch r.Path { // signing in from an MCP client, which oauth_test.go checks
		case "/.well-known/oauth-protected-resource", "/.well-known/oauth-protected-resource/mcp",
			"/.well-known/oauth-authorization-server", "/oauth/authorize", "/oauth/token", "/oauth/register":
			continue
		}
		path := param.ReplaceAllString(r.Path, "dummy")
		res, _ := do(t, app, r.Method, path, opts{})
		redirect := res.StatusCode >= 300 && res.StatusCode < 400 && res.Header.Get("Location") == "/login"
		if res.StatusCode != http.StatusUnauthorized && !redirect {
			bad = append(bad, r.Method+" "+r.Path)
		}
		checked++
	}
	return bad, checked
}

func TestEveryRouteRequiresAuth(t *testing.T) {
	app, _ := newApp(t)
	// /mcp skips the session middleware, so pin that it still wants a token.
	for _, method := range []string{"GET", "POST", "DELETE"} {
		if res, _ := do(t, app, method, "/mcp", opts{}); res.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s /mcp without a token: %d", method, res.StatusCode)
		}
	}
	bad, checked := unprotected(t, app)
	if len(bad) > 0 {
		t.Errorf("routes open to signed-out requests: %v", bad)
	}
	if checked < 10 {
		t.Errorf("only %d routes checked", checked)
	}
}

func TestRouteWalkCanFail(t *testing.T) {
	open := fiber.New()
	open.Get("/things/:id", func(c *fiber.Ctx) error { return c.SendString("secret") })
	open.Post("/things", func(c *fiber.Ctx) error { return c.Redirect("/elsewhere") })
	bad, _ := unprotected(t, open)
	for _, want := range []string{"GET /things/:id", "POST /things"} {
		if !slices.Contains(bad, want) {
			t.Errorf("walk missed %s: %v", want, bad)
		}
	}
}

func TestSignedOut(t *testing.T) {
	app, _ := newApp(t)
	for _, path := range []string{"/", "/clients", "/nope", "/LOGIN", "/login/", "/static", "/static/nope", "/static/../clients"} {
		res, _ := do(t, app, "GET", path, opts{})
		if res.StatusCode != 303 && res.StatusCode != 404 {
			t.Errorf("GET %s: %d", path, res.StatusCode)
		}
	}
	res, _ := do(t, app, "GET", "/clients", opts{headers: map[string]string{"HX-Request": "true"}})
	if res.StatusCode != 401 || res.Header.Get("HX-Redirect") != "/login" {
		t.Errorf("htmx: %d", res.StatusCode)
	}
	if res, _ := do(t, app, "POST", "/clients", opts{}); res.StatusCode != 401 {
		t.Errorf("write: %d", res.StatusCode)
	}
	if res, _ := do(t, app, "GET", "/", opts{cookie: "forged"}); res.StatusCode != 303 {
		t.Errorf("forged cookie: %d", res.StatusCode)
	}
}

func TestLoginLogout(t *testing.T) {
	app, d := newApp(t)
	form := addUser(t, d)

	res, body := do(t, app, "POST", "/login", opts{form: url.Values{"email": {"a@b.co"}, "password": {"nope-nope"}}})
	if res.StatusCode != 422 || cookieFrom(res) != nil || !strings.Contains(body, "Wrong email or password.") {
		t.Fatalf("bad login: %d", res.StatusCode)
	}

	res, _ = do(t, app, "POST", "/login", opts{form: form})
	c := cookieFrom(res)
	if res.StatusCode != 303 || res.Header.Get("Location") != "/" || c == nil {
		t.Fatalf("login: %d", res.StatusCode)
	}
	if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode || c.Path != "/" {
		t.Errorf("cookie flags: %+v", c)
	}

	for _, path := range []string{"/", "/clients", "/time", "/invoices", "/expenses", "/recurring", "/mileage", "/reports", "/settings"} {
		res, body := do(t, app, "GET", path, opts{cookie: c.Value})
		if res.StatusCode != 200 || !strings.Contains(body, `aria-current="page"`) {
			t.Errorf("GET %s: %d", path, res.StatusCode)
		}
	}

	res, _ = do(t, app, "POST", "/logout", opts{cookie: c.Value})
	if res.StatusCode != 303 || cookieFrom(res) == nil || cookieFrom(res).Value != "" {
		t.Fatalf("logout: %d", res.StatusCode)
	}
	if res, _ := do(t, app, "GET", "/", opts{cookie: c.Value}); res.StatusCode != 303 {
		t.Errorf("session survived logout: %d", res.StatusCode)
	}
}

func TestRotationSendsNewCookie(t *testing.T) {
	d := deps.New(testutil.NewDB(t), true)
	now := time.Now()
	d.Now = func() time.Time { return now }
	app, err := server.New(d, base)
	if err != nil {
		t.Fatal(err)
	}
	res, _ := do(t, app, "POST", "/login", opts{form: addUser(t, d)})
	old := cookieFrom(res).Value

	now = now.Add(25 * time.Hour)
	res, _ = do(t, app, "GET", "/", opts{cookie: old})
	fresh := cookieFrom(res)
	if res.StatusCode != 200 || fresh == nil || fresh.Value == old {
		t.Fatalf("no rotation: %d", res.StatusCode)
	}
	now = now.Add(time.Hour)
	if res, _ := do(t, app, "GET", "/", opts{cookie: old}); res.StatusCode != 303 {
		t.Errorf("old token still works: %d", res.StatusCode)
	}
}

func TestOriginCheck(t *testing.T) {
	app, d := newApp(t)
	form := addUser(t, d)
	cases := []struct {
		origin, referer string
		want            int
	}{
		{base, "", 303},
		{"HTTPS://Books.test:443", "", 303},
		{"", base + "/login", 303},
		{"", "", 403},
		{"null", base + "/login", 403},
		{"http://books.test", "", 403},
		{"https://books.test.evil.example", "", 403},
		{"", "https://evil.example/https://books.test", 403},
	}
	for _, c := range cases {
		res, _ := do(t, app, "POST", "/login", opts{form: form, headers: map[string]string{"Origin": c.origin, "Referer": c.referer}})
		if res.StatusCode != c.want {
			t.Errorf("origin=%q referer=%q: %d, want %d", c.origin, c.referer, res.StatusCode, c.want)
		}
	}
	for _, method := range []string{"PUT", "PATCH", "DELETE"} {
		if res, _ := do(t, app, method, "/", opts{headers: map[string]string{"Origin": "https://evil.example"}}); res.StatusCode != 403 {
			t.Errorf("%s: %d", method, res.StatusCode)
		}
	}
	if _, err := server.New(d, ""); err == nil {
		t.Error("empty base URL should be refused")
	}
}

func TestLoginRateLimit(t *testing.T) {
	d := deps.New(testutil.NewDB(t), true)
	now := time.Now()
	d.Now = func() time.Time { return now }
	app, err := server.New(d, base)
	if err != nil {
		t.Fatal(err)
	}
	form := addUser(t, d)
	bad := url.Values{"email": {"x@b.co"}, "password": {"whatever1"}}
	from := func(ip string, f url.Values) int {
		res, _ := do(t, app, "POST", "/login", opts{form: f, headers: map[string]string{"X-Real-IP": ip}})
		return res.StatusCode
	}
	for i := range 10 {
		if got := from("1.1.1.1", bad); got != 422 {
			t.Fatalf("try %d: %d", i, got)
		}
	}
	if got := from("1.1.1.1", form); got != 429 {
		t.Errorf("limited client: %d", got)
	}
	if got := from("2.2.2.2", form); got != 303 {
		t.Errorf("other client: %d", got)
	}
	now = now.Add(5 * time.Minute)
	if got := from("1.1.1.1", form); got != 303 {
		t.Errorf("after window: %d", got)
	}
}

func TestPublicRoutesAndHeaders(t *testing.T) {
	app, d := newApp(t)

	res, _ := do(t, app, "GET", "/login", opts{})
	if res.StatusCode != 200 {
		t.Fatal(res.StatusCode)
	}
	for k, want := range map[string]string{
		"X-Content-Type-Options": "nosniff", "X-Frame-Options": "DENY",
		"Strict-Transport-Security": "max-age=31536000", "Cache-Control": "no-store",
	} {
		if got := res.Header.Get(k); got != want {
			t.Errorf("%s = %q", k, got)
		}
	}
	if csp := res.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'self'") || strings.Contains(csp, "unsafe") {
		t.Errorf("CSP: %s", csp)
	}

	// Every stylesheet and script the layout links must be served.
	_, page := do(t, app, "GET", "/login", opts{})
	assets := regexp.MustCompile(`/static/[^"]+`).FindAllString(page, -1)
	if len(assets) < 9 {
		t.Fatalf("assets: %v", assets)
	}
	for _, a := range assets {
		if res, _ := do(t, app, "GET", a, opts{}); res.StatusCode != 200 {
			t.Errorf("GET %s: %d", a, res.StatusCode)
		}
	}

	if res, body := do(t, app, "GET", "/health", opts{}); res.StatusCode != 200 || body != "up" {
		t.Errorf("health: %d %q", res.StatusCode, body)
	}
	d.DB.Close()
	if res, body := do(t, app, "GET", "/health", opts{}); res.StatusCode != 503 || body != "down" {
		t.Errorf("health with db closed: %d %q", res.StatusCode, body)
	}
}

// A route added later must not be reachable through the public /static prefix.
func TestStaticDoesNotFallThrough(t *testing.T) {
	app, _ := newApp(t)
	app.Get("/:a/:b", func(c *fiber.Ctx) error { return c.SendString("secret") })
	if res, body := do(t, app, "GET", "/static/nope", opts{}); res.StatusCode != 404 || body == "secret" {
		t.Errorf("fell through: %d %q", res.StatusCode, body)
	}
}
