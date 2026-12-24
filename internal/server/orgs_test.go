package server_test

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"ledger/internal/apitokens"
	"ledger/internal/auth"
	"ledger/internal/clients"
	"ledger/internal/dates"
	"ledger/internal/expenses"
	"ledger/internal/invoicing"
	"ledger/internal/mileage"
	"ledger/internal/orgctx"
	"ledger/internal/otherincome"
	"ledger/internal/reports"
	"ledger/internal/server"
	"ledger/internal/server/deps"
	"ledger/internal/testutil"
	"ledger/internal/timetracking"
)

// A signed-in person with two orgs can switch between them, and only between
// the orgs they belong to.
func TestSwitchingOrgs(t *testing.T) {
	x := newTwoOrgs(t)
	ctx := context.Background()
	alice := uuid.MustParse(x.a.user)
	// A third org that Alice is not in.
	var third string
	if err := x.d.DB.QueryRow(`INSERT INTO orgs (name) VALUES ('Charlie Org') RETURNING id`).Scan(&third); err != nil {
		t.Fatal(err)
	}

	// With one org there is no menu.
	if body := x.web.get("/"); strings.Contains(body, `name="org_id"`) {
		t.Error("the org menu shows for someone in one org")
	}

	if err := x.d.Auth.AddMember(ctx, alice, uuid.MustParse(x.b.org), auth.RoleMember); err != nil {
		t.Fatal(err)
	}
	body := x.web.get("/clients", "Alpha Client")
	if !strings.Contains(body, `name="org_id"`) || !strings.Contains(body, "Bravo Org") {
		t.Error("the org menu is missing for someone in two orgs")
	}
	if strings.Contains(body, "Bravo Client") {
		t.Error("the other org's records show before switching")
	}

	post := func(org string) int {
		res, _ := do(t, x.web.app, "POST", "/org", opts{cookie: x.web.cookie, form: url.Values{"org_id": {org}}})
		return res.StatusCode
	}
	if got := post(x.b.org); got != 303 {
		t.Fatalf("switch: %d", got)
	}
	body = x.web.get("/clients", "Bravo Client")
	if strings.Contains(body, "Alpha Client") {
		t.Error("the old org's records show after switching")
	}
	// A record of the org left behind is now not found.
	if res, _ := do(t, x.web.app, "GET", "/clients/"+x.a.client, opts{cookie: x.web.cookie}); res.StatusCode != 404 {
		t.Errorf("a record of the previous org: %d, want 404", res.StatusCode)
	}

	// An org the person is not in, one that does not exist, and junk all look the same.
	for _, bad := range []string{third, uuid.NewString(), "not-an-id", ""} {
		if got := post(bad); got != 404 {
			t.Errorf("switch to %q: %d, want 404", bad, got)
		}
	}
	x.web.get("/clients", "Bravo Client") // still in org B

	// Leaving an org ends the session's use of it at once.
	if _, err := x.d.DB.Exec(`DELETE FROM memberships WHERE user_id = $1 AND org_id = $2`, alice, x.b.org); err != nil {
		t.Fatal(err)
	}
	if res, _ := do(t, x.web.app, "GET", "/clients", opts{cookie: x.web.cookie}); res.StatusCode != 303 {
		t.Errorf("a session in an org the person left: %d, want a redirect to login", res.StatusCode)
	}
}

// A login with no org is refused, and a new login starts in the oldest org.
func TestLoginNeedsAnOrg(t *testing.T) {
	app, d := newApp(t)
	ctx := context.Background()
	form := addLogin(t, d)
	if res, _ := do(t, app, "POST", "/login", opts{form: form}); res.StatusCode != 403 || cookieFrom(res) != nil {
		t.Errorf("login with no org: %d, want 403 and no cookie", res.StatusCode)
	}
	id, _ := d.Auth.UserByEmail(ctx, "a@b.co")
	first, _ := d.Auth.CreateOrg(ctx, "First Org")
	second, _ := d.Auth.CreateOrg(ctx, "Second Org")
	for _, org := range []uuid.UUID{first, second} {
		if err := d.Auth.AddMember(ctx, id, org, auth.RoleMember); err != nil {
			t.Fatal(err)
		}
	}
	res, _ := do(t, app, "POST", "/login", opts{form: form})
	if cookieFrom(res) == nil {
		t.Fatalf("login: %d", res.StatusCode)
	}
	var current uuid.UUID
	if err := d.DB.QueryRow(`SELECT org_id FROM sessions`).Scan(&current); err != nil || current != first {
		t.Errorf("a new login is in %v (%v), want the oldest org %v", current, err, first)
	}
}

// Rule 6: every service call fails without an org, instead of reading everything.
func TestServicesFailClosedWithoutAnOrg(t *testing.T) {
	_, d := newApp(t)
	ctx := context.Background() // no org
	id := uuid.New()
	now := time.Now()
	calls := map[string]func() error{
		"clients.List":         func() error { _, err := clients.List(ctx, d.DB, true); return err },
		"clients.Get":          func() error { _, err := clients.Get(ctx, d.DB, id); return err },
		"clients.Create":       func() error { _, err := clients.Create(ctx, d.DB, clients.Input{Name: "x"}); return err },
		"clients.ListProjects": func() error { _, err := clients.ListProjects(ctx, d.DB, id, true); return err },
		"expenses.Categories":  func() error { _, err := expenses.Categories(ctx, d.DB); return err },
		"expenses.Get":         func() error { _, err := expenses.Get(ctx, d.DB, id); return err },
		"expenses.List": func() error {
			_, err := expenses.List(ctx, d.DB, expenses.Filter{From: dates.New(2026, 1, 1), To: dates.New(2026, 12, 31)})
			return err
		},
		"expenses.Rules":    func() error { _, err := expenses.Rules(ctx, d.DB); return err },
		"expenses.Receipts": func() error { _, err := expenses.Receipts(ctx, d.DB, id); return err },
		"invoicing.Get":     func() error { _, err := invoicing.Get(ctx, d.DB, id); return err },
		"invoicing.List":    func() error { _, err := invoicing.List(ctx, d.DB, now, invoicing.Filter{}); return err },
		"invoicing.Create":  func() error { _, err := invoicing.Create(ctx, d.DB, now, invoicing.Input{ClientID: id}); return err },
		"timetracking.Get":  func() error { _, err := timetracking.Get(ctx, d.DB, id); return err },
		"timetracking.List": func() error {
			_, _, err := timetracking.List(ctx, d.DB, timetracking.Filter{From: dates.New(2026, 1, 1), To: dates.New(2026, 12, 31)})
			return err
		},
		"timetracking.Running": func() error { _, err := timetracking.Running(ctx, d.DB); return err },
		"mileage.List":         func() error { _, err := mileage.List(ctx, d.DB, 2026, 1); return err },
		"mileage.Rates":        func() error { _, err := mileage.Rates(ctx, d.DB); return err },
		"otherincome.List":     func() error { _, _, err := otherincome.List(ctx, d.DB, dates.Date{}, dates.Date{}, 1); return err },
		"reports.OpenTable":    func() error { _, err := reports.OpenTable(ctx, d.DB, "clients"); return err },
		"reports.OpenReceipts": func() error { _, err := reports.OpenReceipts(ctx, d.DB); return err },
		"apitokens.List":       func() error { _, err := apitokens.List(ctx, d.DB); return err },
		"apitokens.Create":     func() error { _, err := apitokens.Create(ctx, d.DB, "x", false); return err },
		"apitokens.Revoke":     func() error { return apitokens.Revoke(ctx, d.DB, id, now) },
	}
	for name, call := range calls {
		if err := call(); !errors.Is(err, orgctx.ErrNoOrg) {
			t.Errorf("%s without an org: %v, want ErrNoOrg", name, err)
		}
	}
}

// Only an owner manages the business profile and API tokens. A member is
// refused on every route of those pages, and is not shown the links.
func TestOnlyAnOwnerManagesSettingsAndTokens(t *testing.T) {
	x := newTwoOrgs(t)
	status := func(method, path string, form url.Values) int {
		res, _ := do(t, x.web.app, method, path, opts{cookie: x.web.cookie, form: form})
		return res.StatusCode
	}
	if body := x.web.get("/settings", "Business"); !strings.Contains(body, `href="/settings/tokens"`) || !strings.Contains(body, `href="/settings/business"`) {
		t.Error("an owner is not shown the settings and tokens links")
	}
	for _, p := range []string{"/settings/tokens", "/settings/business"} {
		if got := status("GET", p, nil); got != 200 {
			t.Errorf("owner: GET %s %d", p, got)
		}
	}

	// Alice drops to a member of org A.
	if _, err := x.d.DB.Exec(`UPDATE memberships SET role = 'member' WHERE user_id = $1 AND org_id = $2`, x.a.user, x.a.org); err != nil {
		t.Fatal(err)
	}
	body := x.web.get("/settings")
	if strings.Contains(body, `href="/settings/tokens"`) || strings.Contains(body, `href="/settings/business"`) {
		t.Error("a member is shown the settings or tokens link")
	}
	before := x.fingerprint(x.a.org)
	for _, r := range []struct {
		method, path string
		form         url.Values
	}{
		{"GET", "/settings/tokens", nil},
		{"POST", "/settings/tokens", url.Values{"name": {"sneaky"}, "can_write": {"1"}}},
		{"GET", "/settings/tokens/" + x.a.token + "/revoke", nil},
		{"POST", "/settings/tokens/" + x.a.token + "/revoke", url.Values{}},
		{"GET", "/settings/business", nil},
		{"POST", "/settings/business", url.Values{"name": {"Hijacked"}, "timezone": {"UTC"}, "next_number": {"1"}, "next_number_was": {"1"}}},
	} {
		if got := status(r.method, r.path, r.form); got != 403 {
			t.Errorf("member: %s %s %d, want 403", r.method, r.path, got)
		}
	}
	if x.fingerprint(x.a.org) != before {
		t.Error("a member changed the org's settings or tokens")
	}
	// The rest of the org's records stay open to a member.
	x.web.get("/clients/"+x.a.client, "Alpha")
}

// The last owner cannot be demoted, so an org never ends up with nobody who can
// manage it or act for its API tokens. A second owner makes the demotion fine.
func TestTheLastOwnerCannotBeDemoted(t *testing.T) {
	_, d := newApp(t)
	ctx := context.Background()
	org, _ := d.Auth.CreateOrg(ctx, "Solo Org")
	one, err := d.Auth.CreateUser(ctx, "one@b.co", "password123")
	if err != nil {
		t.Fatal(err)
	}
	two, _ := d.Auth.CreateUser(ctx, "two@b.co", "password123")
	if err := d.Auth.AddMember(ctx, one, org, auth.RoleOwner); err != nil {
		t.Fatal(err)
	}
	if err := d.Auth.AddMember(ctx, one, org, auth.RoleMember); err == nil {
		t.Fatal("the only owner was demoted")
	}
	if role, _ := d.Auth.RoleIn(ctx, one, org); role != auth.RoleOwner {
		t.Errorf("role after the refused demotion: %q", role)
	}
	// A member being made a member again, or an owner added, is fine.
	if err := d.Auth.AddMember(ctx, two, org, auth.RoleMember); err != nil {
		t.Fatalf("adding a member: %v", err)
	}
	if err := d.Auth.AddMember(ctx, two, org, auth.RoleOwner); err != nil {
		t.Fatalf("promoting: %v", err)
	}
	if err := d.Auth.AddMember(ctx, one, org, auth.RoleMember); err != nil {
		t.Errorf("demoting one of two owners: %v", err)
	}
	// Now two is the last owner.
	if err := d.Auth.AddMember(ctx, two, org, auth.RoleMember); err == nil {
		t.Error("the new last owner was demoted")
	}
}

// A bad org or role leaves no half-made account to trip over on the retry.
func TestCreateUserInOrgIsAllOrNothing(t *testing.T) {
	_, d := newApp(t)
	ctx := context.Background()
	org, _ := d.Auth.CreateOrg(ctx, "Real Org")
	count := func() (n int) {
		if err := d.DB.QueryRow(`SELECT count(*) FROM users`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if _, err := d.Auth.CreateUserInOrg(ctx, "new@b.co", "password123", uuid.New(), auth.RoleMember); err == nil {
		t.Error("an account was made in an org that does not exist")
	}
	if _, err := d.Auth.CreateUserInOrg(ctx, "new@b.co", "password123", org, "admin"); err == nil {
		t.Error("an account was made with a made-up role")
	}
	if n := count(); n != 0 {
		t.Fatalf("%d users left behind by failed creates", n)
	}
	id, err := d.Auth.CreateUserInOrg(ctx, "new@b.co", "password123", org, auth.RoleMember)
	if err != nil {
		t.Fatalf("the retry: %v", err)
	}
	if role, err := d.Auth.RoleIn(ctx, id, org); err != nil || role != auth.RoleMember {
		t.Errorf("role %q (%v)", role, err)
	}
	if _, err := d.Auth.CreateUserInOrg(ctx, "NEW@b.co", "password123", org, auth.RoleMember); !errors.Is(err, auth.ErrUserExists) {
		t.Errorf("a duplicate email: %v", err)
	}
}

// Changing a password signs the account out of every org, together with the change.
func TestSetPasswordEndsSessionsInEveryOrg(t *testing.T) {
	_, d := newApp(t)
	ctx := context.Background()
	first, _ := d.Auth.CreateOrg(ctx, "First Org")
	second, _ := d.Auth.CreateOrg(ctx, "Second Org")
	id, _ := d.Auth.CreateUser(ctx, "me@b.co", "password123")
	other, _ := d.Auth.CreateUser(ctx, "other@b.co", "password123")
	for _, org := range []uuid.UUID{first, second} {
		for _, u := range []uuid.UUID{id, other} {
			if err := d.Auth.AddMember(ctx, u, org, auth.RoleMember); err != nil {
				t.Fatal(err)
			}
			if _, err := d.Auth.CreateSession(ctx, u, org, time.Now()); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := d.Auth.SetPassword(ctx, "me@b.co", "newpassword123"); err != nil {
		t.Fatal(err)
	}
	var mine, theirs int
	if err := d.DB.QueryRow(`SELECT count(*) FILTER (WHERE user_id = $1), count(*) FILTER (WHERE user_id = $2) FROM sessions`, id, other).Scan(&mine, &theirs); err != nil {
		t.Fatal(err)
	}
	if mine != 0 || theirs != 2 {
		t.Errorf("sessions left: mine %d (want 0), the other account's %d (want 2)", mine, theirs)
	}
}

// Members get the books but not the export, which also holds the org's member
// emails, token names and business profile.
func TestOnlyAnOwnerExports(t *testing.T) {
	x := newTwoOrgs(t)
	status := func() int {
		res, _ := do(t, x.web.app, "GET", "/settings/export", opts{cookie: x.web.cookie})
		return res.StatusCode
	}
	if got := status(); got != 200 {
		t.Fatalf("owner: %d", got)
	}
	if body := x.web.get("/settings"); !strings.Contains(body, `href="/settings/export"`) {
		t.Error("an owner is not shown the export link")
	}
	if _, err := x.d.DB.Exec(`UPDATE memberships SET role = 'member' WHERE user_id = $1 AND org_id = $2`, x.a.user, x.a.org); err != nil {
		t.Fatal(err)
	}
	if got := status(); got != 403 {
		t.Errorf("member: %d, want 403", got)
	}
	if body := x.web.get("/settings"); strings.Contains(body, `href="/settings/export"`) {
		t.Error("a member is shown the export link")
	}
}

// An email longer than any address is refused before it is kept as a budget key.
func TestLoginRefusesAnEnormousEmail(t *testing.T) {
	app, d := newApp(t)
	form := addLogin(t, d)
	form.Set("email", strings.Repeat("a", 5000)+"@b.co")
	res, _ := do(t, app, "POST", "/login", opts{form: form})
	if res.StatusCode != 422 || cookieFrom(res) != nil {
		t.Errorf("enormous email: %d", res.StatusCode)
	}
}

// Someone who knows an email and fails ten times is stopped, but the real
// person at another address still gets in.
func TestLockoutIsNotUsableAgainstAnotherPerson(t *testing.T) {
	d := deps.New(testutil.NewDB(t), true)
	app, err := server.New(d, base)
	if err != nil {
		t.Fatal(err)
	}
	form := addUser(t, d)
	bad := url.Values{"email": {form.Get("email")}, "password": {"wrong-password"}}
	from := func(ip string, f url.Values) int {
		res, _ := do(t, app, "POST", "/login", opts{form: f, headers: map[string]string{"X-Real-IP": ip}})
		return res.StatusCode
	}
	for range 10 {
		if got := from("9.9.9.9", bad); got != 422 {
			t.Fatalf("the attacker's failure: %d", got)
		}
	}
	if got := from("9.9.9.9", bad); got != 429 {
		t.Errorf("an eleventh failure from the same address: %d, want 429", got)
	}
	if got := from("8.8.8.8", form); got != 303 {
		t.Errorf("the owner from another address: %d, want 303", got)
	}
}
