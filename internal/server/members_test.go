package server_test

import (
	"context"
	"net/url"
	"strings"
	"testing"

	"github.com/google/uuid"

	"ledger/internal/auth"
)

// membersFixture is org A (Alpha, signed in as its owner) plus:
//   - carol: member of A and of B (B is her fallback),
//   - dave: member of A only,
//   - erin: a second owner of A.
//
// bravo (owner of B only) comes from newTwoOrgs.
type membersFixture struct {
	twoOrgs
	carol, dave, erin string
}

func newMembersFixture(t *testing.T) membersFixture {
	t.Helper()
	x := newTwoOrgs(t)
	ctx := context.Background()
	add := func(email, org, role string) string {
		id, err := x.d.Auth.UserByEmail(ctx, email)
		if err != nil {
			if id, err = x.d.Auth.CreateUser(ctx, email, "password123"); err != nil {
				t.Fatal(err)
			}
		}
		if err := x.d.Auth.AddMember(ctx, id, uuid.MustParse(org), role); err != nil {
			t.Fatal(err)
		}
		return id.String()
	}
	f := membersFixture{twoOrgs: x}
	f.carol = add("carol@b.co", x.a.org, auth.RoleMember)
	add("carol@b.co", x.b.org, auth.RoleMember)
	f.dave = add("dave@b.co", x.a.org, auth.RoleMember)
	f.erin = add("erin@b.co", x.a.org, auth.RoleOwner)
	return f
}

// login signs in as one of the fixture's people and returns their browser.
func (f membersFixture) login(email string) webClient {
	f.t.Helper()
	res, _ := do(f.t, f.web.app, "POST", "/login", opts{form: url.Values{"email": {email}, "password": {"password123"}}})
	c := cookieFrom(res)
	if c == nil {
		f.t.Fatalf("login as %s: %d", email, res.StatusCode)
	}
	return webClient{f.t, f.web.app, c.Value}
}

func (f membersFixture) role(user, org string) string {
	f.t.Helper()
	role, err := f.d.Auth.RoleIn(context.Background(), uuid.MustParse(user), uuid.MustParse(org))
	if err != nil {
		return ""
	}
	return role
}

func (f membersFixture) post(c webClient, path string, form url.Values) int {
	f.t.Helper()
	res, _ := do(f.t, c.app, "POST", path, opts{cookie: c.cookie, form: form})
	return res.StatusCode
}

func TestMembersPageListsTheOrgsPeopleOnly(t *testing.T) {
	f := newMembersFixture(t)
	body := f.web.get("/settings/members", "alpha@b.co", "carol@b.co", "dave@b.co", "erin@b.co", "owner", "member")
	if strings.Contains(body, "bravo@b.co") {
		t.Error("the page lists someone who is only in the other org")
	}
	// The help box names the exact command with this org's id, and says nothing
	// about a password.
	for _, want := range []string{"createuser", "-org " + f.a.org, "-join"} {
		if !strings.Contains(body, want) {
			t.Errorf("help box lacks %q", want)
		}
	}
	if strings.Contains(body, f.b.org) {
		t.Error("the page shows the other org's id")
	}
	f.web.get("/settings", `href="/settings/members"`)
}

func TestMembersScreenIsOwnerOnly(t *testing.T) {
	f := newMembersFixture(t)
	carol := f.login("carol@b.co") // a member of A
	if body := carol.get("/settings"); strings.Contains(body, `href="/settings/members"`) {
		t.Error("a member is shown the members link")
	}
	for _, r := range []struct {
		method, path string
		form         url.Values
	}{
		{"GET", "/settings/members", nil},
		{"GET", "/settings/members/" + f.dave + "/remove", nil},
		{"POST", "/settings/members/" + f.dave + "/remove", url.Values{}},
		{"POST", "/settings/members/" + f.dave + "/role", url.Values{"role": {"owner"}}},
		// A member promoting themselves.
		{"POST", "/settings/members/" + f.carol + "/role", url.Values{"role": {"owner"}}},
	} {
		res, _ := do(t, carol.app, r.method, r.path, opts{cookie: carol.cookie, form: r.form})
		if res.StatusCode != 403 {
			t.Errorf("member: %s %s %d, want 403", r.method, r.path, res.StatusCode)
		}
	}
	if f.role(f.dave, f.a.org) != auth.RoleMember || f.role(f.carol, f.a.org) != auth.RoleMember {
		t.Error("a member changed roles")
	}
	// Signed out.
	for _, p := range []string{"/settings/members", "/settings/members/" + f.dave + "/remove"} {
		if res, _ := do(t, f.web.app, "GET", p, opts{}); res.StatusCode != 303 {
			t.Errorf("signed out GET %s: %d", p, res.StatusCode)
		}
	}
	if res, _ := do(t, f.web.app, "POST", "/settings/members/"+f.dave+"/remove", opts{}); res.StatusCode != 401 {
		t.Errorf("signed out POST: %d", res.StatusCode)
	}
	// A cross-site POST is refused before the handler.
	res, _ := do(t, f.web.app, "POST", "/settings/members/"+f.dave+"/remove",
		opts{cookie: f.web.cookie, headers: map[string]string{"Origin": "https://evil.test"}})
	if res.StatusCode != 403 || f.role(f.dave, f.a.org) == "" {
		t.Errorf("cross-origin remove: %d", res.StatusCode)
	}
}

func TestOwnerChangesARole(t *testing.T) {
	f := newMembersFixture(t)
	if got := f.post(f.web, "/settings/members/"+f.dave+"/role", url.Values{"role": {"owner"}}); got != 303 {
		t.Fatalf("promote: %d", got)
	}
	if f.role(f.dave, f.a.org) != auth.RoleOwner {
		t.Error("dave is not an owner")
	}
	// Dave now reaches the owner screens, at once.
	f.login("dave@b.co").get("/settings/tokens")
	if got := f.post(f.web, "/settings/members/"+f.dave+"/role", url.Values{"role": {"member"}}); got != 303 {
		t.Fatalf("demote: %d", got)
	}
	if f.role(f.dave, f.a.org) != auth.RoleMember {
		t.Error("dave is still an owner")
	}
	for _, bad := range []string{"", "admin", "OWNER", "owner "} {
		if got := f.post(f.web, "/settings/members/"+f.dave+"/role", url.Values{"role": {bad}}); got != 422 {
			t.Errorf("role %q: %d, want 422", bad, got)
		}
	}
	if f.role(f.dave, f.a.org) != auth.RoleMember {
		t.Error("an invalid role changed dave")
	}
}

func TestOwnerCannotChangeOrRemoveThemselves(t *testing.T) {
	f := newMembersFixture(t) // erin is a second owner, so this is not the last-owner rule
	me := f.a.user
	if got := f.post(f.web, "/settings/members/"+me+"/role", url.Values{"role": {"member"}}); got != 422 {
		t.Errorf("self demote: %d, want 422", got)
	}
	if got := f.post(f.web, "/settings/members/"+me+"/remove", url.Values{}); got != 422 {
		t.Errorf("self remove: %d, want 422", got)
	}
	if f.role(me, f.a.org) != auth.RoleOwner {
		t.Error("an owner changed their own membership here")
	}
	// No remove or demote controls for the signed-in person's own row.
	body := f.web.get("/settings/members")
	if strings.Contains(body, "/settings/members/"+me+"/") {
		t.Error("the page offers controls on the owner's own row")
	}
}

// The service refuses to leave an org with no owner, whoever asks.
func TestTheLastOwnerCannotBeRemovedOrDemotedHere(t *testing.T) {
	_, d := newApp(t)
	ctx := context.Background()
	org, _ := d.Auth.CreateOrg(ctx, "Solo Org")
	one, _ := d.Auth.CreateUser(ctx, "one@b.co", "password123")
	two, _ := d.Auth.CreateUser(ctx, "two@b.co", "password123")
	for id, role := range map[uuid.UUID]string{one: auth.RoleOwner, two: auth.RoleMember} {
		if err := d.Auth.AddMember(ctx, id, org, role); err != nil {
			t.Fatal(err)
		}
	}
	// "two" is not an owner: even if a request got past the gate, the service
	// refuses, and the only owner stays.
	if err := d.Auth.RemoveMember(ctx, two, org, one); err == nil {
		t.Error("a non-owner removed the only owner")
	}
	if err := d.Auth.ChangeMemberRole(ctx, two, org, one, auth.RoleMember); err == nil {
		t.Error("a non-owner demoted the only owner")
	}
	// An actor who is no longer an owner by the time the change runs (two owners
	// demoting each other at once) cannot leave the org ownerless.
	if err := d.Auth.AddMember(ctx, two, org, auth.RoleOwner); err != nil {
		t.Fatal(err)
	}
	if err := d.Auth.ChangeMemberRole(ctx, two, org, one, auth.RoleMember); err != nil {
		t.Fatalf("one of two owners demoting the other: %v", err)
	}
	if err := d.Auth.ChangeMemberRole(ctx, one, org, two, auth.RoleMember); err == nil {
		t.Error("the demoted owner demoted the last owner")
	}
	if err := d.Auth.RemoveMember(ctx, one, org, two); err == nil {
		t.Error("the demoted owner removed the last owner")
	}
	if role, _ := d.Auth.RoleIn(ctx, two, org); role != auth.RoleOwner {
		t.Errorf("last owner's role: %q", role)
	}
	if _, err := d.Auth.OldestOwner(ctx, org); err != nil {
		t.Errorf("org has no owner: %v", err)
	}
}

func TestAMembershipOfAnotherOrgIsNotFound(t *testing.T) {
	f := newMembersFixture(t)
	bravo := f.b.user
	unknown := uuid.NewString()
	for _, id := range []string{bravo, unknown, "not-an-id"} {
		for _, r := range []struct {
			method, path string
			form         url.Values
		}{
			{"GET", "/settings/members/" + id + "/remove", nil},
			{"POST", "/settings/members/" + id + "/remove", url.Values{}},
			{"POST", "/settings/members/" + id + "/role", url.Values{"role": {"member"}}},
		} {
			res, _ := do(t, f.web.app, r.method, r.path, opts{cookie: f.web.cookie, form: r.form})
			if res.StatusCode != 404 {
				t.Errorf("%s %s: %d, want 404", r.method, r.path, res.StatusCode)
			}
		}
	}
	if f.role(bravo, f.b.org) != auth.RoleOwner {
		t.Error("org A's owner changed org B's membership")
	}
	// A person in both orgs: removing them from A leaves their place in B alone.
	if got := f.post(f.web, "/settings/members/"+f.carol+"/remove", url.Values{}); got != 303 {
		t.Fatalf("remove carol: %d", got)
	}
	if f.role(f.carol, f.b.org) != auth.RoleMember {
		t.Error("removal from A took carol out of B")
	}
}

// Removal cuts access on the next request: a session working in the org moves to
// another org the person belongs to, or ends if there is none. Nothing of org A
// stays reachable.
func TestRemovedMemberLosesTheOrgOnTheNextRequest(t *testing.T) {
	f := newMembersFixture(t)
	carol, dave := f.login("carol@b.co"), f.login("dave@b.co")
	carol.get("/clients/"+f.a.client, "Alpha")
	dave.get("/clients/"+f.a.client, "Alpha")

	for _, id := range []string{f.carol, f.dave} {
		if got := f.post(f.web, "/settings/members/"+id+"/remove", url.Values{}); got != 303 {
			t.Fatalf("remove %s: %d", id, got)
		}
	}

	// Carol falls back to B (her other org), and sees only B.
	body := carol.get("/clients", "Bravo Client")
	if strings.Contains(body, "Alpha") {
		t.Error("carol still sees org A after removal")
	}
	if res, _ := do(t, carol.app, "GET", "/clients/"+f.a.client, opts{cookie: carol.cookie}); res.StatusCode != 404 {
		t.Errorf("carol opening an org A record: %d, want 404", res.StatusCode)
	}
	// Switching back is refused like any org she is not in.
	if res, _ := do(t, carol.app, "POST", "/org", opts{cookie: carol.cookie, form: url.Values{"org_id": {f.a.org}}}); res.StatusCode != 404 {
		t.Errorf("carol switching back to A: %d, want 404", res.StatusCode)
	}

	// Dave was only in A: signed out.
	for _, p := range []string{"/", "/clients/" + f.a.client} {
		if res, _ := do(t, dave.app, "GET", p, opts{cookie: dave.cookie}); res.StatusCode != 303 || res.Header.Get("Location") != "/login" {
			t.Errorf("dave GET %s: %d, want a redirect to login", p, res.StatusCode)
		}
	}
	var n int
	if err := f.d.DB.QueryRow(`SELECT count(*) FROM sessions WHERE user_id = $1`, f.dave).Scan(&n); err != nil || n != 0 {
		t.Errorf("dave's sessions left: %d (%v)", n, err)
	}
	// Dave cannot sign back in either.
	res, _ := do(t, f.web.app, "POST", "/login", opts{form: url.Values{"email": {"dave@b.co"}, "password": {"password123"}}})
	if res.StatusCode != 403 || cookieFrom(res) != nil {
		t.Errorf("dave login after removal: %d", res.StatusCode)
	}
	// Other people's sessions in A are untouched.
	f.web.get("/clients", "Alpha Client")
}
