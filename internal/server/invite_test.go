package server_test

import (
	"context"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/drkgrntt/appkit/invite"
	"github.com/drkgrntt/appkit/mail"
	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"

	"ledger/internal/auth"
	"ledger/internal/server"
	"ledger/internal/server/deps"
	"ledger/internal/testutil"
)

type inviteBox struct {
	mu   sync.Mutex
	sent []mail.Message
}

func (b *inviteBox) Send(_ context.Context, m mail.Message) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sent = append(b.sent, m)
	return nil
}

type inviteWorld struct {
	t   *testing.T
	app *fiber.App
	d   deps.Deps
	box *inviteBox
}

func newInviteWorld(t *testing.T, mailOn bool) inviteWorld {
	t.Helper()
	d := deps.New(testutil.NewDB(t), true)
	box := &inviteBox{}
	d.Mail = nil
	if mailOn {
		d.Mail = box
	}
	app, err := server.New(d, base)
	if err != nil {
		t.Fatal(err)
	}
	return inviteWorld{t, app, d, box}
}

// person makes an account in an org and signs it in.
func (w inviteWorld) person(email string, org uuid.UUID, role string) string {
	w.t.Helper()
	if _, err := w.d.Auth.CreateUserInOrg(context.Background(), email, "password123", org, role); err != nil {
		w.t.Fatal(err)
	}
	return w.login(email, "password123")
}

func (w inviteWorld) login(email, password string) string {
	w.t.Helper()
	res, _ := do(w.t, w.app, "POST", "/login", opts{form: url.Values{"email": {email}, "password": {password}}})
	c := cookieFrom(res)
	if c == nil {
		w.t.Fatalf("login as %s: %d", email, res.StatusCode)
	}
	return c.Value
}

func (w inviteWorld) org(name string) uuid.UUID {
	w.t.Helper()
	id, err := w.d.Auth.CreateOrg(context.Background(), name)
	if err != nil {
		w.t.Fatal(err)
	}
	return id
}

func (w inviteWorld) post(cookie, path string, form url.Values) (int, string) {
	w.t.Helper()
	res, body := do(w.t, w.app, "POST", path, opts{cookie: cookie, form: form})
	return res.StatusCode, body
}

func (w inviteWorld) page(cookie, path string) (int, string) {
	w.t.Helper()
	res, body := do(w.t, w.app, "GET", path, opts{cookie: cookie})
	return res.StatusCode, body
}

func (w inviteWorld) count(query string, args ...any) (n int) {
	w.t.Helper()
	if err := w.d.DB.QueryRow(query, args...).Scan(&n); err != nil {
		w.t.Fatal(err)
	}
	return n
}

// mails waits for sending to finish, then returns and forgets what was sent.
func (w inviteWorld) mails() []mail.Message {
	w.d.Tasks.Wait()
	w.box.mu.Lock()
	defer w.box.mu.Unlock()
	out := w.box.sent
	w.box.sent = nil
	return out
}

func (w inviteWorld) invite(cookie, email string) string {
	w.t.Helper()
	if code, body := w.post(cookie, invite.CreatePath, url.Values{"email": {email}}); code != 200 {
		w.t.Fatalf("invite: %d %s", code, body)
	}
	m := w.mails()
	if len(m) != 1 {
		w.t.Fatalf("%d mails, want 1", len(m))
	}
	_, after, ok := strings.Cut(m[0].Text, base+invite.AcceptPath+"#token=")
	if !ok {
		w.t.Fatalf("no link in %q", m[0].Text)
	}
	return strings.Fields(after)[0]
}

func newAccountForm(token string) url.Values {
	return url.Values{"token": {token}, "step": {"create"}, "new_password": {"guest-password"}, "confirm_password": {"guest-password"}}
}

func TestAnOwnerInvitesAndTheInviteeJoins(t *testing.T) {
	w := newInviteWorld(t, true)
	org := w.org("Acme")
	owner := w.person("owner@b.co", org, auth.RoleOwner)
	member := w.person("member@b.co", org, auth.RoleMember)

	if _, body := w.page(owner, "/settings"); !strings.Contains(body, `action="`+invite.CreatePath+`"`) {
		t.Fatal("an owner is not offered invites")
	}
	if _, body := w.page(member, "/settings"); strings.Contains(body, invite.CreatePath) {
		t.Error("a member is offered invites")
	}
	if code, _ := w.post(member, invite.CreatePath, url.Values{"email": {"guest@b.co"}}); code != 403 {
		t.Errorf("a member invites: %d", code)
	}
	if code, _ := w.post("", invite.CreatePath, url.Values{"email": {"guest@b.co"}}); code == 200 {
		t.Errorf("signed out invites: %d", code)
	}

	token := w.invite(owner, "guest@b.co")
	if _, body := w.page(owner, "/settings"); !strings.Contains(body, "guest@b.co") || !strings.Contains(body, "/revoke") {
		t.Error("the pending invite is not listed with a way to revoke it")
	}
	if code, body := w.page("", invite.AcceptPath); code != 200 || !strings.Contains(body, `src="/account-link.js"`) {
		t.Fatalf("accept page: %d", code)
	}
	if code, body := w.post("", invite.AcceptPath, url.Values{"token": {token}}); code != 200 || !strings.Contains(body, "new_password") {
		t.Fatalf("with the token: %d %s", code, body)
	}
	if res, _ := do(t, w.app, "POST", invite.AcceptPath, opts{form: newAccountForm(token), headers: map[string]string{"Origin": "https://evil.test"}}); res.StatusCode != 403 {
		t.Errorf("cross-origin accept: %d", res.StatusCode)
	}
	if code, body := w.post("", invite.AcceptPath, newAccountForm(token)); code != 200 {
		t.Fatalf("accept: %d %s", code, body)
	}
	guest := w.login("guest@b.co", "guest-password")
	if code, _ := w.page(guest, "/settings"); code != 200 {
		t.Errorf("the new member's settings: %d", code)
	}
	if w.count(`SELECT count(*) FROM memberships m JOIN users u ON u.id = m.user_id WHERE u.email = 'guest@b.co' AND m.org_id = $1 AND m.role = 'member'`, org) != 1 {
		t.Error("not a member of the org")
	}
	if m := w.mails(); len(m) != 1 || m[0].To != "owner@b.co" {
		t.Errorf("mail to the inviter: %+v", m)
	}
	if code, _ := w.post("", invite.AcceptPath, newAccountForm(token)); code != 422 {
		t.Errorf("the link works twice: %d", code)
	}
}

func TestAnotherOrgCannotRevokeAnInvite(t *testing.T) {
	w := newInviteWorld(t, true)
	a, b := w.org("Alpha"), w.org("Bravo")
	alpha := w.person("alpha@b.co", a, auth.RoleOwner)
	bravo := w.person("bravo@b.co", b, auth.RoleOwner)
	w.invite(bravo, "bravo-guest@b.co")
	var id string
	if err := w.d.DB.QueryRow(`SELECT id FROM invites WHERE org_id = $1`, b).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if code, _ := w.post(alpha, invite.CreatePath+"/"+id+"/revoke", url.Values{}); code != 404 {
		t.Errorf("another org's invite: %d, want 404", code)
	}
	if _, body := w.page(alpha, "/settings"); strings.Contains(body, "bravo-guest@b.co") {
		t.Error("another org's invite is listed")
	}
	if code, _ := w.post(bravo, invite.CreatePath+"/"+id+"/revoke", url.Values{}); code != 303 || w.count(`SELECT count(*) FROM invites`) != 0 {
		t.Errorf("own revoke: %d", code)
	}
}

func TestTheDemoAccountCannotInviteOrAccept(t *testing.T) {
	w := newInviteWorld(t, true)
	demoOrg := uuid.MustParse("de300000-0000-4000-8000-000000000001")
	if _, err := w.d.DB.Exec(`INSERT INTO orgs (id, name) VALUES ($1, 'Demo')`, demoOrg); err != nil {
		t.Fatal(err)
	}
	if _, err := w.d.DB.Exec(`INSERT INTO users (id, email, password_hash) VALUES ('de300000-0000-4000-8000-000000000002', 'demo@example.com', '!')`); err != nil {
		t.Fatal(err)
	}
	// Even an owner of the demo org cannot invite into it.
	demo := w.person("owner@b.co", demoOrg, auth.RoleOwner)
	if code, _ := w.post(demo, invite.CreatePath, url.Values{"email": {"guest@b.co"}}); code != 403 {
		t.Errorf("invite into the demo org: %d", code)
	}
	if _, body := w.page(demo, "/settings"); strings.Contains(body, invite.CreatePath) {
		t.Error("the demo org is offered invites")
	}
	real := w.person("real@b.co", w.org("Acme"), auth.RoleOwner)
	token := w.invite(real, "demo@example.com")
	if code, _ := w.post("", invite.AcceptPath, url.Values{"token": {token}}); code != 422 {
		t.Errorf("the demo account accepts: %d", code)
	}
}

func TestInvitesAreOffWithoutEmail(t *testing.T) {
	w := newInviteWorld(t, false)
	owner := w.person("owner@b.co", w.org("Acme"), auth.RoleOwner)
	if _, body := w.page(owner, "/settings"); strings.Contains(body, invite.CreatePath) {
		t.Error("invites are offered without email")
	}
	if code, _ := w.post(owner, invite.CreatePath, url.Values{"email": {"guest@b.co"}}); code != 404 {
		t.Errorf("invite: %d", code)
	}
	if code, _ := w.page("", invite.AcceptPath); code != 404 {
		t.Errorf("accept page: %d", code)
	}
}

// Five people by default, and the operator can raise one org's limit.
func TestTheMemberLimit(t *testing.T) {
	w := newInviteWorld(t, true)
	org := w.org("Acme")
	owner := w.person("owner@b.co", org, auth.RoleOwner)
	for _, email := range []string{"a@b.co", "c@b.co", "d@b.co", "e@b.co"} {
		w.invite(owner, email)
	}
	if code, _ := w.post(owner, invite.CreatePath, url.Values{"email": {"f@b.co"}}); code != 422 {
		t.Errorf("a sixth person: %d", code)
	}
	if _, err := w.d.DB.Exec(`UPDATE orgs SET member_limit = 6 WHERE id = $1`, org); err != nil {
		t.Fatal(err)
	}
	w.invite(owner, "f@b.co")
}

// Someone added by command needs no invite, and an old link must not let them
// back in after they are removed.
func TestAddingAMemberByCommandDropsTheirInvite(t *testing.T) {
	w := newInviteWorld(t, true)
	org, other := w.org("Acme"), w.org("Other")
	owner := w.person("owner@b.co", org, auth.RoleOwner)
	rival := w.person("rival@b.co", other, auth.RoleOwner)
	w.invite(owner, "Guest@b.co")
	w.invite(rival, "guest@b.co")
	w.person("guest@b.co", org, auth.RoleMember)
	if w.count(`SELECT count(*) FROM invites WHERE org_id = $1`, org) != 0 {
		t.Error("the invite outlived the membership")
	}
	if w.count(`SELECT count(*) FROM invites WHERE org_id = $1`, other) != 1 {
		t.Error("another org's invite was dropped")
	}
}

func (w inviteWorld) userID(email string) (id string) {
	w.t.Helper()
	if err := w.d.DB.QueryRow(`SELECT id FROM users WHERE email = $1`, email).Scan(&id); err != nil {
		w.t.Fatal(err)
	}
	return id
}

// A member can hold a live invite at a second address. Being removed must not
// leave it as a way back in.
func TestARemovedMemberCannotRejoinWithASecondAddress(t *testing.T) {
	w := newInviteWorld(t, true)
	org, other := w.org("Acme"), w.org("Other")
	owner := w.person("owner@b.co", org, auth.RoleOwner)
	rival := w.person("rival@b.co", other, auth.RoleOwner)
	w.person("member@b.co", org, auth.RoleMember)
	token := w.invite(owner, "Second@b.co")
	w.invite(rival, "second@b.co")
	id := w.userID("member@b.co")
	if _, err := w.d.DB.Exec(`UPDATE users SET email = 'second@b.co' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if code, body := w.post(owner, "/settings/members/"+id+"/remove", url.Values{}); code != 303 {
		t.Fatalf("remove: %d %s", code, body)
	}
	if code, _ := w.post("", invite.AcceptPath, url.Values{"token": {token}}); code != 422 {
		t.Errorf("the removed member's link still works: %d", code)
	}
	if w.count(`SELECT count(*) FROM invites WHERE org_id = $1`, org) != 0 {
		t.Error("the invite outlived the removal")
	}
	if w.count(`SELECT count(*) FROM invites WHERE org_id = $1`, other) != 1 {
		t.Error("another org's invite was dropped")
	}
}

// An owner who is demoted or removed takes their invites with them, which frees
// those places under the limit.
func TestAnOwnersInvitesGoWhenTheyStopBeingOwner(t *testing.T) {
	for _, change := range []string{"role", "remove"} {
		t.Run(change, func(t *testing.T) {
			w := newInviteWorld(t, true)
			org, other := w.org("Acme"), w.org("Other")
			owner := w.person("owner@b.co", org, auth.RoleOwner)
			second := w.person("second@b.co", org, auth.RoleOwner)
			id := w.userID("second@b.co")
			if _, err := w.d.DB.Exec(`INSERT INTO memberships (user_id, org_id, role) VALUES ($1, $2, 'owner')`, id, other); err != nil {
				t.Fatal(err)
			}
			w.invite(owner, "kept@b.co")
			token := w.invite(second, "a@b.co")
			w.invite(second, "c@b.co")
			if _, err := w.d.DB.Exec(`INSERT INTO invites (org_id, email, token_hash, invited_by_user_id, expires_at)
				VALUES ($1, 'elsewhere@b.co', 'x', $2, now() + interval '1 day')`, other, id); err != nil {
				t.Fatal(err)
			}
			if code, _ := w.post(owner, invite.CreatePath, url.Values{"email": {"e@b.co"}}); code != 422 {
				t.Fatalf("the org is not full: %d", code)
			}
			if code, body := w.post(owner, "/settings/members/"+id+"/"+change, url.Values{"role": {"member"}}); code != 303 {
				t.Fatalf("%s: %d %s", change, code, body)
			}
			if w.count(`SELECT count(*) FROM invites WHERE org_id = $1 AND invited_by_user_id = $2`, org, id) != 0 {
				t.Error("their invites are still listed")
			}
			if w.count(`SELECT count(*) FROM invites WHERE org_id = $1`, org) != 1 {
				t.Error("another owner's invite was dropped")
			}
			if w.count(`SELECT count(*) FROM invites WHERE org_id = $1`, other) != 1 {
				t.Error("their invite in another org was dropped")
			}
			if code, _ := w.post("", invite.AcceptPath, url.Values{"token": {token}}); code != 422 {
				t.Errorf("their link still works: %d", code)
			}
			w.invite(owner, "e@b.co")
		})
	}
}
