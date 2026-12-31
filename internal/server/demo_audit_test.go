package server_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"

	"ledger/internal/desk"
	"ledger/internal/expenses"
	"ledger/internal/orgctx"
	"ledger/internal/server"
	"ledger/internal/server/deps"
	"ledger/internal/testutil"
)

const (
	demoOrgID = "de300000-0000-4000-8000-000000000001"
	demoEmail = "demo@example.com"
	demoPass  = "demo-password-1"
)

// signInDemo seeds the demo account with the real script, gives it a password
// and signs it in.
func signInDemo(t *testing.T, app *fiber.App, d deps.Deps) string {
	t.Helper()
	script, err := os.ReadFile("../../scripts/demo-seed.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(string(script)); err != nil {
		t.Fatal(err)
	}
	if err := d.Auth.SetPassword(context.Background(), demoEmail, demoPass); err != nil {
		t.Fatal(err)
	}
	return cookieFrom(logIn(t, app, demoEmail, demoPass)).Value
}

func TestTheDemoAccountCannotUploadReceipts(t *testing.T) {
	app, d := newApp(t)
	cookie := signInDemo(t, app, d)
	var id uuid.UUID
	if err := d.DB.QueryRow(`SELECT id FROM expenses WHERE org_id = $1 LIMIT 1`, demoOrgID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	pdf := []byte("%PDF-1.7 planted")

	res, body := expensesUploadReq(t, app, "/expenses/"+id.String()+"/receipts", cookie, "a.pdf", pdf)
	if res.StatusCode != 422 || !strings.Contains(body, "demo account") {
		t.Errorf("web upload: %d, want 422 saying the demo account can't", res.StatusCode)
	}
	ctx := orgctx.With(context.Background(), uuid.MustParse(demoOrgID))
	if _, err := expenses.AddReceipt(ctx, d.DB, expenses.ReceiptInput{ExpenseID: id, Filename: "a.pdf", Data: pdf}); err == nil ||
		!strings.Contains(err.Error(), "demo account") {
		t.Errorf("direct upload: %v", err)
	}
	var n int
	if err := d.DB.QueryRow(`SELECT count(*) FROM receipts WHERE org_id = $1`, demoOrgID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("%d demo receipts stored", n)
	}
}

func TestTheDemoAccountGetsNoFeedback(t *testing.T) {
	d := deps.New(testutil.NewDB(t), true)
	d.Desk = &desk.Link{URL: "https://desk.example.com", ProjectID: "p1", Secret: "s"}
	app, err := server.New(d, base)
	if err != nil {
		t.Fatal(err)
	}
	const link = `href="/feedback"`
	cookie := signInDemo(t, app, d)
	if _, home := do(t, app, "GET", "/", opts{cookie: cookie}); strings.Contains(home, link) {
		t.Error("the demo account is shown the Feedback link")
	}
	if res, _ := do(t, app, "GET", "/feedback", opts{cookie: cookie}); res.StatusCode != 404 {
		t.Errorf("demo /feedback: %d, want 404", res.StatusCode)
	}
	res, _ := do(t, app, "POST", "/login", opts{form: addUser(t, d)})
	other := cookieFrom(res).Value
	if _, home := do(t, app, "GET", "/", opts{cookie: other}); !strings.Contains(home, link) {
		t.Error("another account lost the Feedback link")
	}
}

// A copied cookie, including the one in the browser making the change, stops
// working when the password changes.
func TestChangingThePasswordReplacesEverySession(t *testing.T) {
	app, d := newApp(t)
	form := addUser(t, d)
	email, old := form.Get("email"), form.Get("password")
	mine := cookieFrom(logIn(t, app, email, old)).Value
	other := cookieFrom(logIn(t, app, email, old)).Value

	res, body := do(t, app, "POST", "/account", opts{cookie: mine, form: accountForm(old, "new-password-1", "new-password-1")})
	check(t, "change", res.StatusCode, 200, body, "Password changed.")
	fresh := cookieFrom(res)
	if fresh == nil || fresh.Value == "" || fresh.Value == mine {
		t.Fatal("no new session cookie was set")
	}
	for name, cookie := range map[string]string{"the old cookie": mine, "another browser": other} {
		if res, _ := do(t, app, "GET", "/", opts{cookie: cookie}); res.StatusCode != 303 {
			t.Errorf("%s still works: %d", name, res.StatusCode)
		}
	}
	if res, _ := do(t, app, "GET", "/", opts{cookie: fresh.Value}); res.StatusCode != 200 {
		t.Errorf("the new cookie: %d", res.StatusCode)
	}
}
