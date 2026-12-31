package server_test

import (
	"regexp"
	"strings"
	"testing"
)

// On a phone the menu is the only way around, so it needs every section and
// Settings, which holds the way out. CSS shows either it or the desktop bar.
func TestPhoneMenu(t *testing.T) {
	app, d := newApp(t)
	res, _ := do(t, app, "POST", "/login", opts{form: addUser(t, d)})
	cookie := cookieFrom(res).Value
	_, page := do(t, app, "GET", "/invoices", opts{cookie: cookie})

	menu := regexp.MustCompile(`(?s)<details class="menu">.*?</details>`).FindString(page)
	if menu == "" {
		t.Fatal("no menu")
	}
	for _, path := range []string{"/", "/clients", "/time", "/invoices", "/expenses", "/mileage", "/reports", "/settings"} {
		if !strings.Contains(menu, `href="`+path+`"`) {
			t.Errorf("menu lacks %s", path)
		}
	}
	if !strings.Contains(menu, `href="/invoices" aria-current="page"`) || strings.Count(menu, "aria-current") != 1 {
		t.Error("current section not marked")
	}
	// Log out is one tap further, on the Settings page the menu links to.
	_, settings := do(t, app, "GET", "/settings", opts{cookie: cookie})
	if !strings.Contains(settings, `action="/logout"`) {
		t.Error("settings lacks log out")
	}
}
