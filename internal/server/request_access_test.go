package server_test

import (
	"strings"
	"testing"
)

const accessURL = "https://forms.example.com/f/ledger"

// accessLink is how the login page points at the request form.
const accessLink = `href="/request-access"`

func TestRequestAccessOffWhenUnset(t *testing.T) {
	t.Setenv("ACCESS_FORM_URL", "")
	app, _ := newApp(t)
	if res, _ := do(t, app, "GET", "/request-access", opts{}); res.StatusCode != 404 {
		t.Errorf("GET /request-access with no ACCESS_FORM_URL: %d, want 404", res.StatusCode)
	}
	if _, page := do(t, app, "GET", "/login", opts{}); strings.Contains(page, accessLink) {
		t.Error("login page links to /request-access with no ACCESS_FORM_URL")
	}
}

func TestRequestAccessOnWhenSet(t *testing.T) {
	t.Setenv("ACCESS_FORM_URL", accessURL)
	app, _ := newApp(t)

	res, page := do(t, app, "GET", "/request-access", opts{})
	if res.StatusCode != 200 {
		t.Fatalf("GET /request-access signed out: %d, want 200", res.StatusCode)
	}
	if !strings.Contains(page, `action="`+accessURL+`"`) {
		t.Errorf("form action is not %s", accessURL)
	}
	if !strings.Contains(page, `method="post"`) {
		t.Error("form is not method post")
	}
	for _, field := range []string{`name="name"`, `name="email"`, `name="service"`, `name="when"`, `name="website"`} {
		if !strings.Contains(page, field) {
			t.Errorf("form has no %s", field)
		}
	}
	if !strings.Contains(page, `value="ledger"`) {
		t.Error("service field is not the app name ledger")
	}

	if _, login := do(t, app, "GET", "/login", opts{}); !strings.Contains(login, accessLink) {
		t.Error("login page has no link to /request-access")
	}
}

func TestRequestAccessInvalidURLBehavesAsUnset(t *testing.T) {
	for _, bad := range []string{"http://x", "javascript:alert(1)", "not a url",
		// These would add to the Content-Security-Policy.
		"https://a;b.example.com/f", "https://a,b.example.com/f", "https://a'b.example.com/f", `https://a"b.example.com/f`, "https://a b.example.com/f"} {
		t.Run(bad, func(t *testing.T) {
			t.Setenv("ACCESS_FORM_URL", bad)
			app, _ := newApp(t)
			if res, _ := do(t, app, "GET", "/request-access", opts{}); res.StatusCode != 404 {
				t.Errorf("GET /request-access with %q: %d, want 404", bad, res.StatusCode)
			}
			if _, page := do(t, app, "GET", "/login", opts{}); strings.Contains(page, accessLink) {
				t.Errorf("login page links to /request-access with %q", bad)
			}
		})
	}
}

func TestRequestAccessCSPAllowsOnlyTheFormOrigin(t *testing.T) {
	t.Setenv("ACCESS_FORM_URL", accessURL)
	app, _ := newApp(t)

	const wantRequest = "default-src 'self'; frame-ancestors 'none'; base-uri 'self'; form-action 'self' https://forms.example.com; object-src 'none'"
	const wantLogin = "default-src 'self'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'; object-src 'none'"

	if res, _ := do(t, app, "GET", "/request-access", opts{}); res.Header.Get("Content-Security-Policy") != wantRequest {
		t.Errorf("CSP on /request-access: %q, want %q", res.Header.Get("Content-Security-Policy"), wantRequest)
	}
	if res, _ := do(t, app, "GET", "/login", opts{}); res.Header.Get("Content-Security-Policy") != wantLogin {
		t.Errorf("CSP on /login: %q, want %q", res.Header.Get("Content-Security-Policy"), wantLogin)
	}
}

// The forms service refuses a post without the human check, so the page must
// carry it, and only this page may load it.
func TestRequestAccessTurnstile(t *testing.T) {
	for _, key := range []string{"", "test-site-key"} {
		t.Setenv("ACCESS_FORM_URL", accessURL)
		t.Setenv("TURNSTILE_SITE_KEY", key)
		app, _ := newApp(t)
		res, page := do(t, app, "GET", "/request-access", opts{})
		csp := res.Header.Get("Content-Security-Policy")
		for _, got := range []bool{
			strings.Contains(page, `data-sitekey="test-site-key"`),
			strings.Contains(page, `src="https://challenges.cloudflare.com/turnstile/v0/api.js"`),
			strings.Contains(csp, "script-src 'self' https://challenges.cloudflare.com;"),
			strings.Contains(csp, "frame-src https://challenges.cloudflare.com;"),
		} {
			if got != (key != "") {
				t.Errorf("key %q: widget or policy wrong, csp %q", key, csp)
			}
		}
		if login, _ := do(t, app, "GET", "/login", opts{}); strings.Contains(login.Header.Get("Content-Security-Policy"), "cloudflare") {
			t.Error("login page policy allows cloudflare")
		}
	}
}
