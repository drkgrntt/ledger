package server_test

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"

	"ledger/internal/apitokens"
	"ledger/internal/auth"
	"ledger/internal/clients"
	"ledger/internal/dates"
	"ledger/internal/orgctx"
	"ledger/internal/server/deps"
	"ledger/internal/timetracking"
)

// addMember makes an account and puts it in org.
func addMember(t *testing.T, d deps.Deps, org uuid.UUID, email, role string) uuid.UUID {
	t.Helper()
	user, err := d.Auth.CreateUserInOrg(context.Background(), email, "password123", org, role)
	if err != nil {
		t.Fatal(err)
	}
	return user
}

// Who logged an entry shows only in an org with two or more people, and another
// org's size and people never come into it.
func TestTimeShowsWhoLoggedIt(t *testing.T) {
	app, d := newApp(t)
	res, _ := do(t, app, "POST", "/login", opts{form: addUser(t, d)})
	web := webClient{t, app, cookieFrom(res).Value}
	ctx := testOrg(t, d)
	org := ensureOrg(t, d)

	// A second org with two people of its own.
	other, err := d.Auth.CreateOrg(context.Background(), "Other")
	if err != nil {
		t.Fatal(err)
	}
	zed := addMember(t, d, other, "zed@other.example", auth.RoleOwner)
	addMember(t, d, other, "yan@other.example", auth.RoleMember)
	logTime := func(ctx context.Context, note string) uuid.UUID {
		t.Helper()
		client, err := clients.Create(ctx, d.DB, clients.Input{Name: note + " client"})
		if err != nil {
			t.Fatal(err)
		}
		day, err := dates.Parse(d.Now().UTC().Format("2006-01-02"))
		if err != nil {
			t.Fatal(err)
		}
		id, err := timetracking.Create(ctx, d.DB, timetracking.EntryInput{ClientID: client.ID, WorkDate: day, DurationSeconds: 3600, Note: note})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	logTime(orgctx.WithUser(orgctx.With(context.Background(), other), zed), "Elsewhere")
	mine := logTime(ctx, "Mine")
	day := d.Now().UTC().Format("2006-01-02")
	list := "/time?from=" + day + "&to=" + day

	s, err := connect(t, listen(t, app), newToken(t, d, false))
	if err != nil {
		t.Fatal(err)
	}
	search := func() map[string]any {
		return must(t, s, "search_time", map[string]any{"from": day, "to": day})
	}
	const export = "/settings/export/tables/time_entries"

	// Alone in the org: nothing names anyone.
	for _, path := range []string{list, "/time/" + mine.String() + "/edit"} {
		if body := web.get(path); strings.Contains(body, "Logged by") {
			t.Errorf("solo org: %s names who logged it", path)
		}
	}
	if _, ok := items(search())[0].(map[string]any)["logged_by"]; ok {
		t.Error("solo org: MCP names who logged it")
	}
	if body := web.get(export); strings.Contains(body, "logged_by") {
		t.Errorf("solo org: export names who logged it: %s", body)
	}

	jake := addMember(t, d, org, "jake@example.com", auth.RoleMember)
	his := logTime(orgctx.WithUser(ctx, jake), "His")

	body := web.get(list, "Logged by a<", "Logged by jake<")
	if strings.Contains(body, "example.com<") || strings.Contains(body, "zed") || strings.Contains(body, "Elsewhere") {
		t.Errorf("list shows a whole address or the other org: %s", body)
	}
	web.get("/time/"+his.String()+"/edit", "Logged by jake")
	who := map[string]any{}
	for _, it := range items(search()) {
		e := it.(map[string]any)
		who[e["note"].(string)] = e["logged_by"]
	}
	if len(who) != 2 || who["Mine"] != "a" || who["His"] != "jake" {
		t.Errorf("MCP logged_by: %v", who)
	}
	body = web.get(export, ",logged_by\n", ",a\n", ",jake\n")
	if strings.Contains(body, "zed") || strings.Contains(body, "Elsewhere") || strings.Count(body, "\n") != 3 {
		t.Errorf("export: %s", body)
	}
}

// Time logged over MCP is the token maker's while they are in the org, and the
// oldest owner's otherwise.
func TestMCPTimeIsCreditedToTheTokenMaker(t *testing.T) {
	app, d := newApp(t)
	ensureOwner(t, d)
	org := ensureOrg(t, d)
	ctx := testOrg(t, d)
	owner, err := d.Auth.OldestOwner(context.Background(), org)
	if err != nil {
		t.Fatal(err)
	}
	client, err := clients.Create(ctx, d.DB, clients.Input{Name: "Acme"})
	if err != nil {
		t.Fatal(err)
	}
	endpoint := listen(t, app)
	creditedTo := func(secret string) (user uuid.UUID) {
		t.Helper()
		s, err := connect(t, endpoint, secret)
		if err != nil {
			t.Fatal(err)
		}
		out := must(t, s, "log_time", map[string]any{"client_id": client.ID.String(), "duration": "1"})
		if err := d.DB.QueryRow(`SELECT user_id FROM time_entries WHERE id = $1 AND org_id = $2`, out["id"], org).Scan(&user); err != nil {
			t.Fatal(err)
		}
		return user
	}
	token := func(maker uuid.UUID) string {
		t.Helper()
		secret, err := apitokens.Create(orgctx.WithUser(ctx, maker), d.DB, "t", true)
		if err != nil {
			t.Fatal(err)
		}
		return secret
	}

	// A second person, who is also in another org.
	jake := addMember(t, d, org, "jake@example.com", auth.RoleOwner)
	other, err := d.Auth.CreateOrg(context.Background(), "Other")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Auth.AddMember(context.Background(), jake, other, auth.RoleOwner); err != nil {
		t.Fatal(err)
	}
	secret := token(jake)
	if got := creditedTo(secret); got != jake {
		t.Errorf("owner's token: credited to %v, want the maker %v", got, jake)
	}
	// Demoted: still a member, so still theirs.
	if err := d.Auth.AddMember(context.Background(), jake, org, auth.RoleMember); err != nil {
		t.Fatal(err)
	}
	if got := creditedTo(secret); got != jake {
		t.Errorf("member's token: credited to %v, want the maker %v", got, jake)
	}
	// Gone from this org without the token being revoked (their other org does
	// not count).
	if _, err := d.DB.Exec(`DELETE FROM memberships WHERE user_id = $1 AND org_id = $2`, jake, org); err != nil {
		t.Fatal(err)
	}
	if got := creditedTo(secret); got != owner {
		t.Errorf("former member's token: credited to %v, want the oldest owner %v", got, owner)
	}
	// A token from before makers were recorded.
	legacy := token(owner)
	if _, err := d.DB.Exec(`UPDATE api_tokens SET created_by_user_id = NULL WHERE org_id = $1`, org); err != nil {
		t.Fatal(err)
	}
	if got := creditedTo(legacy); got != owner {
		t.Errorf("legacy token: credited to %v, want the oldest owner %v", got, owner)
	}
}
