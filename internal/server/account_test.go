package server_test

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
)

func accountForm(current, next, confirm string) url.Values {
	return url.Values{"current_password": {current}, "new_password": {next}, "confirm_password": {confirm}}
}

func logIn(t *testing.T, app *fiber.App, email, password string) *http.Response {
	t.Helper()
	res, _ := do(t, app, "POST", "/login", opts{form: url.Values{"email": {email}, "password": {password}}})
	return res
}

func TestChangePasswordFromTheAccountPage(t *testing.T) {
	app, d := newApp(t)
	form := addUser(t, d)
	email, old := form.Get("email"), form.Get("password")
	mine := cookieFrom(logIn(t, app, email, old)).Value
	other := cookieFrom(logIn(t, app, email, old)).Value // a second browser

	res, page := do(t, app, "GET", "/account", opts{cookie: mine})
	if res.StatusCode != 200 || !strings.Contains(page, "Change password") || !strings.Contains(page, email) {
		t.Fatalf("account page: %d %s", res.StatusCode, page)
	}
	for _, c := range []struct {
		form url.Values
		want string
	}{
		{accountForm("not-the-password", "new-password-1", "new-password-1"), "current password is wrong"},
		{accountForm(old, "new-password-1", "different-password"), "do not match"},
		{accountForm(old, "short", "short"), "Password must be"},
		{accountForm(old, old, old), "different"},
	} {
		res, body := do(t, app, "POST", "/account", opts{cookie: mine, form: c.form})
		if res.StatusCode != 422 || !strings.Contains(body, c.want) {
			t.Errorf("want 422 with %q, got %d", c.want, res.StatusCode)
		}
	}
	if _, err := d.Auth.Authenticate(context.Background(), email, old); err != nil {
		t.Fatalf("a refused change altered the password: %v", err)
	}

	res, body := do(t, app, "POST", "/account", opts{cookie: mine, form: accountForm(old, "new-password-1", "new-password-1")})
	if res.StatusCode != 200 || !strings.Contains(body, "Password changed.") {
		t.Fatalf("change: %d %s", res.StatusCode, body)
	}
	if strings.Contains(body, "new-password-1") {
		t.Error("the new password was echoed into the page")
	}
	if fresh := cookieFrom(res); fresh == nil {
		t.Error("the browser that changed it got no new cookie")
	} else if res, _ := do(t, app, "GET", "/account", opts{cookie: fresh.Value}); res.StatusCode != 200 {
		t.Errorf("the browser that changed it was signed out: %d", res.StatusCode)
	}
	if res, _ := do(t, app, "GET", "/account", opts{cookie: other}); res.StatusCode != 303 {
		t.Errorf("another session survived: %d", res.StatusCode)
	}
	if res := logIn(t, app, email, old); res.StatusCode != 422 {
		t.Errorf("the old password still logs in: %d", res.StatusCode)
	}
	if res := logIn(t, app, email, "new-password-1"); res.StatusCode != 303 {
		t.Errorf("the new password does not log in: %d", res.StatusCode)
	}
}

// Whose password changes comes from the session, never from the form.
func TestAccountChangeIgnoresWhoTheFormNames(t *testing.T) {
	app, d := newApp(t)
	form := addUser(t, d)
	email, old := form.Get("email"), form.Get("password")
	if _, err := d.Auth.CreateUser(context.Background(), "victim@example.com", "victims-password"); err != nil {
		t.Fatal(err)
	}
	mine := cookieFrom(logIn(t, app, email, old)).Value

	change := accountForm(old, "new-password-1", "new-password-1")
	change.Set("email", "victim@example.com")
	change.Set("user_id", "00000000-0000-0000-0000-000000000000")
	if res, _ := do(t, app, "POST", "/account", opts{cookie: mine, form: change}); res.StatusCode != 200 {
		t.Fatalf("own change: %d", res.StatusCode)
	}
	if _, err := d.Auth.Authenticate(context.Background(), "victim@example.com", "victims-password"); err != nil {
		t.Errorf("somebody else's password was changed: %v", err)
	}
}

func TestGuessingTheCurrentPasswordIsCapped(t *testing.T) {
	app, d := newApp(t)
	form := addUser(t, d)
	email, old := form.Get("email"), form.Get("password")
	mine := cookieFrom(logIn(t, app, email, old)).Value
	for i := 0; i < 10; i++ {
		if res, _ := do(t, app, "POST", "/account", opts{cookie: mine, form: accountForm("guess", "new-password-1", "new-password-1")}); res.StatusCode != 422 {
			t.Fatalf("guess %d: %d", i, res.StatusCode)
		}
	}
	// Even the right password is refused once the allowance is used up.
	if res, _ := do(t, app, "POST", "/account", opts{cookie: mine, form: accountForm(old, "new-password-1", "new-password-1")}); res.StatusCode != 429 {
		t.Errorf("after 10 wrong guesses: %d, want 429", res.StatusCode)
	}
}
