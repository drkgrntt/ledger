package server_test

import (
	"regexp"
	"strings"
	"testing"
)

// On a phone the menu is the only way around, so it needs every section and
// the way out. CSS shows either it or the desktop bar.
func TestPhoneMenu(t *testing.T) {
	app, d := newApp(t)
	res, _ := do(t, app, "POST", "/login", opts{form: addUser(t, d)})
	_, page := do(t, app, "GET", "/invoices", opts{cookie: cookieFrom(res).Value})

	menu := regexp.MustCompile(`(?s)<details class="menu">.*?</details>`).FindString(page)
	if menu == "" {
		t.Fatal("no menu")
	}
	for _, path := range []string{"/", "/clients", "/time", "/invoices", "/expenses", "/recurring", "/mileage", "/reports", "/settings"} {
		if !strings.Contains(menu, `href="`+path+`"`) {
			t.Errorf("menu lacks %s", path)
		}
	}
	if !strings.Contains(menu, `href="/invoices" aria-current="page"`) || strings.Count(menu, "aria-current") != 1 {
		t.Error("current section not marked")
	}
	if !strings.Contains(menu, `action="/logout"`) {
		t.Error("menu lacks log out")
	}
}
