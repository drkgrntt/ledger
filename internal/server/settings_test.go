package server_test

import (
	"net/url"
	"regexp"
	"strings"
	"testing"
)

func TestSettingsHoldsWhatLeftTheHeader(t *testing.T) {
	app, d := newApp(t)
	res, _ := do(t, app, "POST", "/login", opts{form: addUser(t, d)})
	cookie := cookieFrom(res).Value

	_, page := do(t, app, "GET", "/settings", opts{cookie: cookie})
	header := regexp.MustCompile(`(?s)<header.*?</header>`).FindString(page)
	body := strings.Replace(page, header, "", 1)
	for _, want := range []string{`href="/account"`, `href="/settings/tokens"`, `href="/settings/members"`, `action="/logout"`, `action="/settings/theme"`} {
		if !strings.Contains(body, want) {
			t.Errorf("settings is missing %s", want)
		}
	}
	if !strings.Contains(header, `href="/settings" aria-current="page"`) {
		t.Error("header does not mark Settings as current")
	}
	for _, gone := range []string{`href="/account"`, `href="/settings/tokens"`, `href="/settings/members"`, `action="/logout"`} {
		if strings.Contains(header, gone) {
			t.Errorf("header still has %s", gone)
		}
	}
}

func TestThemeChoice(t *testing.T) {
	app, d := newApp(t)
	res, _ := do(t, app, "POST", "/login", opts{form: addUser(t, d)})
	cookie := cookieFrom(res).Value
	post := func(value, session string) (int, string, string) {
		res, _ := do(t, app, "POST", "/settings/theme", opts{cookie: session, form: url.Values{"theme": {value}}})
		set := ""
		for _, c := range res.Cookies() {
			if c.Name == "theme" {
				set = c.Value
			}
		}
		return res.StatusCode, res.Header.Get("Location"), set
	}

	if code, to, set := post("dark", cookie); code != 303 || to != "/settings" || set != "dark" {
		t.Errorf("choosing dark: %d %q %q", code, to, set)
	}
	if _, _, set := post(`dark"><x`, cookie); set != "" {
		t.Errorf("an unknown theme was stored: %q", set)
	}
	if code, _, set := post("dark", ""); code == 303 && set == "dark" || code == 200 {
		t.Errorf("signed out could post: %d", code)
	}

	for sent, want := range map[string]string{
		"":             `<html lang="en">`,
		"theme=dark":   `<html lang="en" data-theme="dark">`,
		"theme=light":  `<html lang="en" data-theme="light">`,
		"theme=purple": `<html lang="en">`,
	} {
		_, page := do(t, app, "GET", "/settings", opts{cookie: cookie, headers: map[string]string{"Cookie": sent}})
		if !strings.Contains(page, want) {
			t.Errorf("cookie %q: page lacks %s", sent, want)
		}
	}
	_, login := do(t, app, "GET", "/login", opts{headers: map[string]string{"Cookie": "theme=dark"}})
	if !strings.Contains(login, `data-theme="dark"`) {
		t.Error("the login page ignores the theme")
	}
}

// Recurring is reached from Expenses, not from the header or the phone menu.
func TestRecurringMovedUnderExpenses(t *testing.T) {
	app, d := newApp(t)
	res, _ := do(t, app, "POST", "/login", opts{form: addUser(t, d)})
	cookie := cookieFrom(res).Value
	headerOf := regexp.MustCompile(`(?s)<header.*?</header>`)

	for _, path := range []string{"/expenses", "/recurring", "/recurring/new"} {
		_, page := do(t, app, "GET", path, opts{cookie: cookie})
		header := headerOf.FindString(page)
		if header == "" || strings.Contains(header, `href="/recurring"`) {
			t.Errorf("%s: header missing or still has Recurring", path)
		}
		if !strings.Contains(header, `href="/expenses" aria-current="page"`) {
			t.Errorf("%s: Expenses is not marked current", path)
		}
	}
	_, page := do(t, app, "GET", "/expenses", opts{cookie: cookie})
	if !strings.Contains(headerOf.ReplaceAllString(page, ""), `href="/recurring"`) {
		t.Error("Expenses page has no link to Recurring")
	}
}

// Every page under Settings, and Account, marks the one Settings link.
func TestSettingsLinkIsCurrentOnItsPages(t *testing.T) {
	app, d := newApp(t)
	res, _ := do(t, app, "POST", "/login", opts{form: addUser(t, d)})
	cookie := cookieFrom(res).Value
	headerOf := regexp.MustCompile(`(?s)<header.*?</header>`)

	for _, path := range []string{"/settings", "/account", "/settings/business", "/settings/categories",
		"/settings/mileage-rates", "/settings/tokens", "/settings/members", "/settings/export"} {
		_, page := do(t, app, "GET", path, opts{cookie: cookie})
		header := headerOf.FindString(page)
		// Once in the bar and once in the phone menu.
		if n := strings.Count(header, `href="/settings" aria-current="page"`); n != 2 {
			t.Errorf("%s: Settings marked current %d times, want 2", path, n)
		}
		if n := strings.Count(header, `href="/settings"`); n != 2 {
			t.Errorf("%s: %d Settings links, want 2", path, n)
		}
	}
}
