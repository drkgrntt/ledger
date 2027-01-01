package server_test

import (
	"context"
	"net/url"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"

	"ledger/internal/auth"
	"ledger/internal/server/deps"
)

const orgPath = "/settings/organization"

// orgOwner signs a@b.co in as the owner of "Test Org", beside an org it is not in.
func orgOwner(t *testing.T) (app *fiber.App, d deps.Deps, cookie string, own, other uuid.UUID) {
	t.Helper()
	app, d = newApp(t)
	res, _ := do(t, app, "POST", "/login", opts{form: addUser(t, d)})
	own = ensureOrg(t, d)
	other, err := d.Auth.CreateOrg(context.Background(), "Other Org")
	if err != nil {
		t.Fatal(err)
	}
	return app, d, cookieFrom(res).Value, own, other
}

func orgName(t *testing.T, d deps.Deps, id uuid.UUID) string {
	t.Helper()
	var name string
	if err := d.DB.QueryRow(`SELECT name FROM orgs WHERE id = $1`, id).Scan(&name); err != nil {
		t.Fatal(err)
	}
	return name
}

func TestSettingsHasAnOrganizationSection(t *testing.T) {
	app, _, cookie, _, _ := orgOwner(t)
	_, page := do(t, app, "GET", "/settings", opts{cookie: cookie})
	_, section, found := strings.Cut(page, "<h2>Organization</h2>")
	if !found {
		t.Fatal("no Organization section")
	}
	section, _, _ = strings.Cut(section, "<h2>")
	for _, want := range []string{`action="` + orgPath + `"`, `value="Test Org"`, `href="/settings/members"`} {
		if !strings.Contains(section, want) {
			t.Errorf("the section is missing %s", want)
		}
	}
	if n := strings.Count(page, `href="/settings/members"`); n != 1 {
		t.Errorf("%d Members links, want 1", n)
	}
}

func TestOwnerRenamesOnlyTheSessionsOrg(t *testing.T) {
	app, d, cookie, own, other := orgOwner(t)
	// An org id from the client, in the form or the query, is ignored.
	res, _ := do(t, app, "POST", orgPath+"?org_id="+other.String()+"&id="+other.String(), opts{cookie: cookie, form: url.Values{
		"name": {"  Renamed Org  "}, "org_id": {other.String()}, "id": {other.String()},
	}})
	if res.StatusCode != 303 || res.Header.Get("Location") != "/settings" {
		t.Fatalf("rename: %d %q", res.StatusCode, res.Header.Get("Location"))
	}
	if got := orgName(t, d, own); got != "Renamed Org" {
		t.Errorf("own org is %q", got)
	}
	if got := orgName(t, d, other); got != "Other Org" {
		t.Errorf("another org was renamed to %q", got)
	}
	if _, page := do(t, app, "GET", "/settings", opts{cookie: cookie}); !strings.Contains(page, `value="Renamed Org"`) {
		t.Error("settings does not show the new name")
	}
}

func TestOrgNameRules(t *testing.T) {
	app, d, cookie, own, _ := orgOwner(t)
	post := func(name string) (int, string) {
		res, page := do(t, app, "POST", orgPath, opts{cookie: cookie, form: url.Values{"name": {name}}})
		return res.StatusCode, page
	}
	for label, name := range map[string]string{
		"empty": "", "blank": "   ", "too long": strings.Repeat("x", 101),
		"two lines": "a\nb", "nul": "a\x00b", "bad utf-8": "a\xffb",
	} {
		code, page := post(name)
		if code != 422 || !strings.Contains(page, "An org name is 1 to 100 characters") {
			t.Errorf("%s: %d", label, code)
		}
		if got := orgName(t, d, own); got != "Test Org" {
			t.Errorf("%s: stored %q", label, got)
		}
	}
	if _, page := post(strings.Repeat("x", 101)); !strings.Contains(page, `value="`+strings.Repeat("x", 101)+`"`) {
		t.Error("a refused name was not kept in the form")
	}
	if code, _ := post(strings.Repeat("x", 100)); code != 303 {
		t.Errorf("100 characters: %d", code)
	}
}

func TestOnlyAnOwnerRenamesTheOrg(t *testing.T) {
	app, d, cookie, own, other := orgOwner(t)
	form := url.Values{"name": {"Taken Over"}}

	for label, o := range map[string]opts{
		"cross origin": {cookie: cookie, form: form, headers: map[string]string{"Origin": "https://evil.test"}},
		"no origin":    {cookie: cookie, form: form, headers: map[string]string{"Origin": ""}},
	} {
		if res, _ := do(t, app, "POST", orgPath, o); res.StatusCode != 403 {
			t.Errorf("%s: %d, want 403", label, res.StatusCode)
		}
	}
	if res, _ := do(t, app, "POST", orgPath, opts{form: form}); res.StatusCode != 401 {
		t.Errorf("signed out: %d, want 401", res.StatusCode)
	}

	// A member here who owns another org is still only a member here.
	user, err := d.Auth.UserByEmail(context.Background(), "a@b.co")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Auth.AddMember(context.Background(), user, other, auth.RoleOwner); err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(`UPDATE memberships SET role = $1 WHERE org_id = $2`, auth.RoleMember, own); err != nil {
		t.Fatal(err)
	}
	if res, _ := do(t, app, "POST", orgPath, opts{cookie: cookie, form: form}); res.StatusCode != 403 {
		t.Errorf("member: %d, want 403", res.StatusCode)
	}
	_, page := do(t, app, "GET", "/settings", opts{cookie: cookie})
	for _, gone := range []string{"<h2>Organization</h2>", orgPath, `href="/settings/members"`} {
		if strings.Contains(page, gone) {
			t.Errorf("a member sees %s", gone)
		}
	}
	if a, b := orgName(t, d, own), orgName(t, d, other); a != "Test Org" || b != "Other Org" {
		t.Errorf("names changed: %q %q", a, b)
	}
}

// The demo login is shared, so even an owner of the demo org can't rename it.
func TestTheDemoOrgCannotBeRenamed(t *testing.T) {
	app, d := newApp(t)
	form := addLogin(t, d)
	demo := uuid.MustParse("de300000-0000-4000-8000-000000000001")
	if _, err := d.DB.Exec(`INSERT INTO orgs (id, name) VALUES ($1, 'Demo')`, demo); err != nil {
		t.Fatal(err)
	}
	user, err := d.Auth.UserByEmail(context.Background(), "a@b.co")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Auth.AddMember(context.Background(), user, demo, auth.RoleOwner); err != nil {
		t.Fatal(err)
	}
	res, _ := do(t, app, "POST", "/login", opts{form: form})
	cookie := cookieFrom(res).Value

	res, page := do(t, app, "POST", orgPath, opts{cookie: cookie, form: url.Values{"name": {"Defaced"}}})
	if res.StatusCode != 422 || !strings.Contains(page, "demo") {
		t.Errorf("demo rename: %d, want 422", res.StatusCode)
	}
	if got := orgName(t, d, demo); got != "Demo" {
		t.Errorf("the demo org is now %q", got)
	}
	if _, page := do(t, app, "GET", "/settings", opts{cookie: cookie}); strings.Contains(page, `action="`+orgPath+`"`) {
		t.Error("the demo org is offered a rename form")
	}
}
