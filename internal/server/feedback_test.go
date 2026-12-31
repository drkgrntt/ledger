package server_test

import (
	"strings"
	"testing"

	"ledger/internal/desk"
	"ledger/internal/server"
	"ledger/internal/server/deps"
	"ledger/internal/testutil"
)

func TestFeedbackLink(t *testing.T) {
	for _, on := range []bool{false, true} {
		d := deps.New(testutil.NewDB(t), true)
		if on {
			d.Desk = &desk.Link{URL: "https://desk.example.com", ProjectID: "p1", Secret: "s"}
		}
		app, err := server.New(d, base)
		if err != nil {
			t.Fatal(err)
		}
		if res, _ := do(t, app, "GET", "/feedback", opts{}); res.StatusCode != 303 || res.Header.Get("Location") != "/login" {
			t.Errorf("signed out: %d %s", res.StatusCode, res.Header.Get("Location"))
		}
		res, _ := do(t, app, "POST", "/login", opts{form: addUser(t, d)})
		cookie := cookieFrom(res).Value
		_, home := do(t, app, "GET", "/", opts{cookie: cookie})
		if strings.Contains(home, `href="/feedback" target="_blank" rel="noopener"`) != on {
			t.Errorf("on=%v: nav link wrong", on)
		}
		res, _ = do(t, app, "GET", "/feedback", opts{cookie: cookie})
		to := res.Header.Get("Location")
		if !on {
			if res.StatusCode != 404 {
				t.Errorf("off: %d", res.StatusCode)
			}
		} else if res.StatusCode != 303 || !strings.HasPrefix(to, "https://desk.example.com/f/p1/enter?t=") || strings.Contains(to, "a@b.co") {
			t.Errorf("on: %d %s", res.StatusCode, to)
		}
	}
}
