package server_test

import (
	"context"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"

	"ledger/internal/mail"
	"ledger/internal/server"
	"ledger/internal/server/deps"
	"ledger/internal/testutil"
)

// linkBox stands in for the mail provider: nothing leaves the test.
type linkBox struct {
	mu   sync.Mutex
	sent []mail.Message
}

func (b *linkBox) Send(_ context.Context, m mail.Message) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sent = append(b.sent, m)
	return nil
}

// recovery is an app whose account email lands in box. box is nil for an app
// with email off.
func recovery(t *testing.T, mailOn bool) (*fiber.App, deps.Deps, *linkBox) {
	t.Helper()
	d := deps.New(testutil.NewDB(t), true)
	box := &linkBox{}
	d.Mail = nil
	if mailOn {
		d.Mail = box
	}
	app, err := server.New(d, base)
	if err != nil {
		t.Fatal(err)
	}
	return app, d, box
}

// mails waits for sending to finish, then returns and forgets what was sent.
func (b *linkBox) mails(d deps.Deps) []mail.Message {
	d.Tasks.Wait()
	b.mu.Lock()
	defer b.mu.Unlock()
	out := b.sent
	b.sent = nil
	return out
}

var linkToken = regexp.MustCompile(regexp.QuoteMeta(base) + `(/[a-z-]+)#token=([A-Za-z0-9_-]{43})\s`)

func tokenFor(t *testing.T, m mail.Message, path string) string {
	t.Helper()
	got := linkToken.FindStringSubmatch(m.Text)
	if got == nil || got[1] != path {
		t.Fatalf("no %s link on the app's own address in %q", path, m.Text)
	}
	return got[2]
}

// sessionFor logs in and returns the cookie's value, or "" when refused.
func sessionFor(t *testing.T, app *fiber.App, email, password string) string {
	t.Helper()
	res, _ := do(t, app, "POST", "/login", opts{form: url.Values{"email": {email}, "password": {password}}})
	if c := cookieFrom(res); res.StatusCode == 303 && c != nil {
		return c.Value
	}
	return ""
}

func status(t *testing.T, app *fiber.App, method, path string, o opts) int {
	t.Helper()
	res, _ := do(t, app, method, path, o)
	return res.StatusCode
}

func newPassword(token, password string) url.Values {
	return url.Values{"token": {token}, "new_password": {password}, "confirm_password": {password}}
}

// The CSP allows no inline script or style, so a page must have none.
func checkNoInline(t *testing.T, path, page string) {
	t.Helper()
	if strings.Contains(page, " style=") || strings.Contains(page, "<style") || strings.Contains(page, "<script>") || strings.Contains(page, " onclick=") {
		t.Errorf("%s has inline script or style", path)
	}
}

func TestForgottenPasswordFromStartToFinish(t *testing.T) {
	app, d, box := recovery(t, true)
	email := addUser(t, d).Get("email")
	mine, other := sessionFor(t, app, email, "password123"), sessionFor(t, app, email, "password123")

	if _, page := do(t, app, "GET", "/login", opts{}); !strings.Contains(page, `href="/forgot-password"`) {
		t.Error("the login page has no forgot password link")
	}
	res, page := do(t, app, "GET", "/forgot-password", opts{})
	if res.StatusCode != 200 {
		t.Fatalf("forgot page: %d", res.StatusCode)
	}
	checkNoInline(t, "/forgot-password", page)
	// A forged Host does not get into the link.
	forged := httptest.NewRequest("POST", "/forgot-password", strings.NewReader(url.Values{"email": {email}}.Encode()))
	forged.Host = "evil.example"
	forged.Header.Set("X-Forwarded-Host", "evil.example")
	forged.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	forged.Header.Set("Origin", base)
	if res, err := app.Test(forged, -1); err != nil || res.StatusCode != 200 {
		t.Fatalf("forgot: %v %v", res, err)
	}
	sent := box.mails(d)
	if len(sent) != 1 || sent[0].To != email || sent[0].FromName != "ledger" || !sent[0].NoTracking {
		t.Fatalf("mail: %+v", sent)
	}
	token := tokenFor(t, sent[0], "/reset-password")

	res, page = do(t, app, "GET", "/reset-password", opts{})
	if res.StatusCode != 200 || !strings.Contains(page, `src="/account-link.js"`) {
		t.Fatalf("reset page: %d %s", res.StatusCode, page)
	}
	checkNoInline(t, "/reset-password", page)
	if res, script := do(t, app, "GET", "/account-link.js", opts{}); res.StatusCode != 200 || !strings.Contains(script, "location.hash") {
		t.Errorf("script: %d", res.StatusCode)
	}

	if _, err := d.DB.Exec(`INSERT INTO api_tokens (org_id, name, token_hash) SELECT org_id, 'proof', 'proofhash' FROM memberships`); err != nil {
		t.Fatal(err)
	}
	res, page = do(t, app, "POST", "/reset-password", opts{form: newPassword(token, "new-password-1")})
	if res.StatusCode != 200 || !strings.Contains(page, "API tokens still work") {
		t.Fatalf("reset: %d %s", res.StatusCode, page)
	}
	if sent := box.mails(d); len(sent) != 1 || sent[0].To != email || !strings.Contains(sent[0].Subject, "password was changed") || !strings.Contains(sent[0].Text, "API tokens still work") {
		t.Errorf("no word that the password changed: %+v", sent)
	}
	var revoked bool
	if err := d.DB.QueryRow(`SELECT revoked_at IS NOT NULL FROM api_tokens`).Scan(&revoked); err != nil || revoked != false {
		t.Errorf("API token revoked = %v, want %v (%v)", revoked, false, err)
	}
	for _, old := range []string{mine, other} {
		if got := status(t, app, "GET", "/account", opts{cookie: old}); got != 303 {
			t.Errorf("a session survived the reset: %d", got)
		}
	}
	if sessionFor(t, app, email, "password123") != "" || sessionFor(t, app, email, "new-password-1") == "" {
		t.Error("the password did not change")
	}
	if got := status(t, app, "POST", "/reset-password", opts{form: newPassword(token, "new-password-2")}); got != 422 {
		t.Errorf("reused link: %d", got)
	}
}

// Every way of changing a password kills a link already sent.
func TestAPasswordChangeDropsPendingLinks(t *testing.T) {
	app, d, box := recovery(t, true)
	email := addUser(t, d).Get("email")
	links := func(current string) (string, string, string) {
		t.Helper()
		mine := sessionFor(t, app, email, current)
		do(t, app, "POST", "/forgot-password", opts{form: url.Values{"email": {email}}, headers: map[string]string{"X-Real-IP": current}})
		reset := tokenFor(t, box.mails(d)[0], "/reset-password")
		if got := status(t, app, "POST", "/account/email", opts{cookie: mine, form: url.Values{"new_email": {"new@example.com"}, "current_password": {current}}}); got != 200 {
			t.Fatalf("ask to change email: %d", got)
		}
		return mine, reset, tokenFor(t, box.mails(d)[1], "/confirm-email")
	}
	dead := func(how, current, reset, confirm string) {
		t.Helper()
		if got := status(t, app, "POST", "/reset-password", opts{form: newPassword(reset, "sneaky-password")}); got != 422 {
			t.Errorf("reset link after %s: %d", how, got)
		}
		mine := sessionFor(t, app, email, current)
		if got := status(t, app, "POST", "/confirm-email", opts{cookie: mine, form: url.Values{"token": {confirm}}}); got != 422 {
			t.Errorf("email link after %s: %d", how, got)
		}
	}

	mine, reset, confirm := links("password123")
	if got := status(t, app, "POST", "/account", opts{cookie: mine, form: accountForm("password123", "new-password-1", "new-password-1")}); got != 200 {
		t.Fatalf("change password: %d", got)
	}
	dead("a change on the account page", "new-password-1", reset, confirm)

	_, reset, confirm = links("new-password-1")
	if err := d.Auth.SetPassword(context.Background(), email, "operator-password"); err != nil {
		t.Fatal(err)
	}
	dead("the operator's reset", "operator-password", reset, confirm)
}

func TestChangeEmailFromTheAccountPage(t *testing.T) {
	app, d, box := recovery(t, true)
	email := addUser(t, d).Get("email")
	mine := sessionFor(t, app, email, "password123")
	ask := url.Values{"new_email": {"new@example.com"}, "current_password": {"password123"}}

	if _, page := do(t, app, "GET", "/account", opts{cookie: mine}); !strings.Contains(page, `action="/account/email"`) {
		t.Fatal("the account page has no email form")
	}
	wrong := url.Values{"new_email": {"new@example.com"}, "current_password": {"nope-nope"}}
	if res, page := do(t, app, "POST", "/account/email", opts{cookie: mine, form: wrong}); res.StatusCode != 422 || !strings.Contains(page, "current password is wrong") {
		t.Errorf("wrong password: %d", res.StatusCode)
	}
	res, page := do(t, app, "POST", "/account/email", opts{cookie: mine, form: ask})
	if res.StatusCode != 200 || !strings.Contains(page, "Check new@example.com") || !strings.Contains(page, email) {
		t.Fatalf("ask: %d %s", res.StatusCode, page)
	}
	sent := box.mails(d)
	if len(sent) != 2 || sent[0].To != email || sent[1].To != "new@example.com" {
		t.Fatalf("mail: %+v", sent)
	}
	token := tokenFor(t, sent[1], "/confirm-email")
	if res, page := do(t, app, "GET", "/confirm-email", opts{}); res.StatusCode != 200 {
		t.Fatalf("confirm page: %d", res.StatusCode)
	} else {
		checkNoInline(t, "/confirm-email", page)
	}
	// Signed out, or signed in as someone else, the link does nothing.
	if res, page := do(t, app, "GET", "/confirm-email", opts{}); res.StatusCode != 200 || !strings.Contains(page, "open the link in the email again") {
		t.Errorf("signed out: %d", res.StatusCode)
	}
	if got := status(t, app, "POST", "/confirm-email", opts{form: url.Values{"token": {token}}}); got != 401 {
		t.Errorf("confirm signed out: %d", got)
	}
	if _, err := d.DB.Exec(`
		WITH u AS (INSERT INTO users (email, password_hash) SELECT 'other@example.com', password_hash FROM users RETURNING id)
		INSERT INTO memberships (user_id, org_id, role) SELECT u.id, m.org_id, 'member' FROM u, memberships m`); err != nil {
		t.Fatal(err)
	}
	if got := status(t, app, "POST", "/confirm-email", opts{cookie: sessionFor(t, app, "other@example.com", "password123"), form: url.Values{"token": {token}}}); got != 403 {
		t.Errorf("confirm as another account: %d", got)
	}
	if got := status(t, app, "POST", "/confirm-email", opts{cookie: mine, form: url.Values{"token": {token}}}); got != 200 {
		t.Fatalf("confirm: %d", got)
	}
	if sessionFor(t, app, email, "password123") != "" || sessionFor(t, app, "new@example.com", "password123") == "" {
		t.Error("the email did not change")
	}
	if got := status(t, app, "POST", "/confirm-email", opts{cookie: sessionFor(t, app, "new@example.com", "password123"), form: url.Values{"token": {token}}}); got != 422 {
		t.Errorf("reused link: %d", got)
	}
}

func TestALinkExpiresAfterAnHour(t *testing.T) {
	d := deps.New(testutil.NewDB(t), true)
	box := &linkBox{}
	now := time.Now()
	d.Mail, d.Now = box, func() time.Time { return now }
	app, err := server.New(d, base)
	if err != nil {
		t.Fatal(err)
	}
	email := addUser(t, d).Get("email")
	do(t, app, "POST", "/forgot-password", opts{form: url.Values{"email": {email}}})
	token := tokenFor(t, box.mails(d)[0], "/reset-password")
	now = now.Add(time.Hour)
	if got := status(t, app, "POST", "/reset-password", opts{form: newPassword(token, "new-password-1")}); got != 422 {
		t.Errorf("expired link: %d", got)
	}
}

func TestSignOutEverywhereFromSettings(t *testing.T) {
	// It needs no email.
	app, d, _ := recovery(t, false)
	email := addUser(t, d).Get("email")
	mine, other := sessionFor(t, app, email, "password123"), sessionFor(t, app, email, "password123")
	if _, page := do(t, app, "GET", "/settings", opts{cookie: mine}); !strings.Contains(page, `action="/settings/sign-out-everywhere"`) || !strings.Contains(page, "API tokens keep working") {
		t.Fatal("Settings has no sign out everywhere, or does not say tokens stay")
	}
	res, _ := do(t, app, "POST", "/settings/sign-out-everywhere", opts{cookie: mine, form: url.Values{}})
	if c := cookieFrom(res); res.StatusCode != 303 || res.Header.Get("Location") != "/login" || c == nil || c.Value != "" {
		t.Fatalf("sign out: %d %v", res.StatusCode, c)
	}
	for _, old := range []string{mine, other} {
		if got := status(t, app, "GET", "/settings", opts{cookie: old}); got != 303 {
			t.Errorf("a session survived: %d", got)
		}
	}
}

func TestAccountRoutesRefuseOtherSitesAndStrangers(t *testing.T) {
	app, d, box := recovery(t, true)
	email := addUser(t, d).Get("email")
	mine := sessionFor(t, app, email, "password123")
	form := url.Values{"email": {email}, "new_email": {"new@example.com"}, "current_password": {"password123"}}
	for _, path := range []string{"/forgot-password", "/reset-password", "/confirm-email", "/account/email", "/settings/sign-out-everywhere"} {
		for _, origin := range []string{"https://evil.example", ""} {
			headers := map[string]string{"Origin": origin}
			if got := status(t, app, "POST", path, opts{cookie: mine, form: form, headers: headers}); got != 403 {
				t.Errorf("%s from %q: %d, want 403", path, origin, got)
			}
		}
	}
	for _, path := range []string{"/account/email", "/settings/sign-out-everywhere"} {
		if got := status(t, app, "POST", path, opts{form: form}); got != 401 {
			t.Errorf("%s signed out: %d, want 401", path, got)
		}
	}
	if sent := box.mails(d); len(sent) != 0 {
		t.Errorf("a refused request sent mail: %+v", sent)
	}
	if got := status(t, app, "GET", "/account", opts{cookie: mine}); got != 200 {
		t.Errorf("a refused request signed the person out: %d", got)
	}
}

func TestWithEmailOffOnlySignOutRemains(t *testing.T) {
	app, d, _ := recovery(t, false)
	email := addUser(t, d).Get("email")
	mine := sessionFor(t, app, email, "password123")
	if _, page := do(t, app, "GET", "/login", opts{}); strings.Contains(page, "forgot-password") {
		t.Error("the login page offers a link that can't work")
	}
	if _, page := do(t, app, "GET", "/account", opts{cookie: mine}); strings.Contains(page, "/account/email") {
		t.Error("the account page offers an email change that can't work")
	}
	form := url.Values{"email": {email}, "new_email": {"new@example.com"}, "current_password": {"password123"}}
	for _, path := range []string{"/forgot-password", "/reset-password", "/confirm-email", "/account/email"} {
		if got := status(t, app, "POST", path, opts{cookie: mine, form: form}); got != 404 {
			t.Errorf("%s: %d, want 404", path, got)
		}
	}
}

func TestSignOutEverywhereCancelsPendingLinks(t *testing.T) {
	app, d, box := recovery(t, true)
	email := addUser(t, d).Get("email")
	mine := sessionFor(t, app, email, "password123")
	do(t, app, "POST", "/forgot-password", opts{form: url.Values{"email": {email}}})
	reset := tokenFor(t, box.mails(d)[0], "/reset-password")
	do(t, app, "POST", "/account/email", opts{cookie: mine, form: url.Values{"new_email": {"new@example.com"}, "current_password": {"password123"}}})
	confirm := tokenFor(t, box.mails(d)[1], "/confirm-email")
	if got := status(t, app, "POST", "/settings/sign-out-everywhere", opts{cookie: mine, form: url.Values{}}); got != 303 {
		t.Fatalf("sign out: %d", got)
	}
	if got := status(t, app, "POST", "/reset-password", opts{form: newPassword(reset, "new-password-1")}); got != 422 {
		t.Errorf("reset link: %d", got)
	}
	mine = sessionFor(t, app, email, "password123")
	if got := status(t, app, "POST", "/confirm-email", opts{cookie: mine, form: url.Values{"token": {confirm}}}); got != 422 {
		t.Errorf("email link: %d", got)
	}
}

// The demo login is shared, so it can use none of this.
func TestTheDemoAccountCanUseNoneOfIt(t *testing.T) {
	app, d, box := recovery(t, true)
	const demo = "de300000-0000-4000-8000-000000000002"
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := d.DB.ExecContext(context.Background(), query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO users (id, email, password_hash) VALUES ($1, 'demo@example.com', '!')`, demo)
	const org = "de300000-0000-4000-8000-000000000001"
	exec(`INSERT INTO orgs (id, name) VALUES ($1, 'Demo')`, org)
	exec(`INSERT INTO memberships (user_id, org_id, role) VALUES ($1, $2, 'member')`, demo, org)
	if err := d.Auth.SetPassword(context.Background(), "demo@example.com", "password123"); err != nil {
		t.Fatal(err)
	}
	cookie := sessionFor(t, app, "demo@example.com", "password123")
	if cookie == "" {
		t.Fatal("the demo account can't log in")
	}
	if _, page := do(t, app, "GET", "/account", opts{cookie: cookie}); strings.Contains(page, "/account/email") {
		t.Error("the demo account is offered an email change")
	}
	if _, page := do(t, app, "GET", "/settings", opts{cookie: cookie}); strings.Contains(page, "sign-out-everywhere") {
		t.Error("the demo account is offered sign out everywhere")
	}
	change := url.Values{"new_email": {"new@example.com"}, "current_password": {"password123"}}
	for _, path := range []string{"/account/email", "/settings/sign-out-everywhere"} {
		if got := status(t, app, "POST", path, opts{cookie: cookie, form: change}); got != 403 {
			t.Errorf("%s: %d, want 403", path, got)
		}
	}
	_, unknown := do(t, app, "POST", "/forgot-password", opts{form: url.Values{"email": {"nobody@example.com"}}})
	res, answer := do(t, app, "POST", "/forgot-password", opts{form: url.Values{"email": {"demo@example.com"}}})
	if res.StatusCode != 200 || answer != unknown {
		t.Errorf("the demo address is answered differently: %d", res.StatusCode)
	}
	if sent := box.mails(d); len(sent) != 0 {
		t.Errorf("mail: %+v", sent)
	}
	if got := status(t, app, "GET", "/account", opts{cookie: cookie}); got != 200 {
		t.Errorf("the demo session ended: %d", got)
	}
}
