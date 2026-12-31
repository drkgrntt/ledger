package server_test

import (
	"context"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"ledger/internal/invoicing"
	"ledger/internal/orgctx"
	"ledger/internal/server"
)

// The demo login is handed to strangers: it cannot change its password, and the
// demo org cannot send email. The data is the real seed script's.
func TestDemoAccountIsLockedDown(t *testing.T) {
	const demoOrg = "de300000-0000-4000-8000-000000000001"
	_, d := newApp(t)
	sender := &stubSender{}
	d.Mail = sender
	app, err := server.New(d, base)
	if err != nil {
		t.Fatal(err)
	}
	script, err := os.ReadFile("../../scripts/demo-seed.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(string(script)); err != nil {
		t.Fatal(err)
	}
	// The operator sets the password from the command line; that stays possible.
	const email, password = "demo@example.com", "demo-password-1"
	if err := d.Auth.SetPassword(context.Background(), email, password); err != nil {
		t.Fatal(err)
	}
	cookie := cookieFrom(logIn(t, app, email, password)).Value

	res, body := do(t, app, "GET", "/account", opts{cookie: cookie})
	check(t, "account page", res.StatusCode, 200, body, "demo account", "cannot be changed")
	if strings.Contains(body, "new_password") {
		t.Error("the demo account is offered the password form")
	}
	res, body = do(t, app, "POST", "/account", opts{cookie: cookie, form: accountForm(password, "new-password-1", "new-password-1")})
	check(t, "password change", res.StatusCode, 422, body, "cannot be changed")
	if _, err := d.Auth.Authenticate(context.Background(), email, password); err != nil {
		t.Errorf("the demo password was changed: %v", err)
	}

	var id uuid.UUID
	if err := d.DB.QueryRow(`SELECT id FROM invoices WHERE org_id = $1 AND number = '1012'`, demoOrg).Scan(&id); err != nil {
		t.Fatal(err)
	}
	path := "/invoices/" + id.String() + "/email"
	res, body = do(t, app, "GET", path, opts{cookie: cookie})
	check(t, "send form", res.StatusCode, 200, body, "cannot send email")
	if strings.Contains(body, `name="to"`) {
		t.Error("the demo account is offered the send form")
	}
	form := url.Values{"to": {"someone@real.example"}, "subject": {"Hi"}, "message": {"Body"}}
	res, body = do(t, app, "POST", path, opts{cookie: cookie, form: form})
	check(t, "send", res.StatusCode, 422, body, "cannot send email")
	// The rule is the org's, whoever is calling and however.
	err = invoicing.Send(orgctx.With(context.Background(), uuid.MustParse(demoOrg)), d.DB, sender, id, time.Now(),
		invoicing.Email{To: "someone@real.example", Subject: "Hi", Message: "Body"})
	if err == nil || !strings.Contains(err.Error(), "cannot send email") {
		t.Errorf("direct send from the demo org: %v", err)
	}
	var status string
	if err := d.DB.QueryRow(`SELECT status FROM invoices WHERE id = $1 AND org_id = $2`, id, demoOrg).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if sender.n != 0 || status != "draft" {
		t.Errorf("sends: %d, status %q", sender.n, status)
	}

	// Somebody else still sees the password form.
	res, _ = do(t, app, "POST", "/login", opts{form: addUser(t, d)})
	res, body = do(t, app, "GET", "/account", opts{cookie: cookieFrom(res).Value})
	check(t, "another account", res.StatusCode, 200, body, "new_password")
}
