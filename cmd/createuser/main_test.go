package main

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"ledger/internal/apitokens"
	"ledger/internal/auth"
	"ledger/internal/orgctx"
	"ledger/internal/testutil"
)

func TestFirstLine(t *testing.T) {
	for in, want := range map[string]string{"pw 1 \n": "pw 1 ", "pw\r\nmore": "pw", "pw": "pw", "": ""} {
		if got, err := firstLine(strings.NewReader(in)); err != nil || got != want {
			t.Errorf("firstLine(%q) = %q, %v", in, got, err)
		}
	}
}

func TestEmailRequired(t *testing.T) {
	if run(options{}) == nil {
		t.Fatal("expected an error")
	}
}

func TestOrgRequiredToCreateOrJoin(t *testing.T) {
	for _, o := range []options{
		{email: "a@b.co"},
		{email: "a@b.co", org: "not-an-id"},
		{email: "a@b.co", join: true},
		{email: "a@b.co", reset: true, join: true},
	} {
		if run(o) == nil {
			t.Errorf("%+v: expected an error", o)
		}
	}
}

func TestRemoveCannotBeCombined(t *testing.T) {
	org := uuid.NewString()
	for _, o := range []options{
		{email: "a@b.co", org: org, remove: true, reset: true},
		{email: "a@b.co", org: org, remove: true, join: true},
		{email: "a@b.co", org: org, remove: true, role: "owner"},
		{email: "a@b.co", org: org, remove: true, role: "member"},
	} {
		err := validate(o)
		if err == nil || !strings.Contains(err.Error(), "-remove") {
			t.Errorf("%+v: %v, want a conflict naming -remove", o, err)
		}
		// run must refuse before it asks for a password or opens the database.
		if run(o) == nil {
			t.Errorf("%+v: run accepted it", o)
		}
	}
	for _, o := range []options{{email: "a@b.co", remove: true}, {email: "a@b.co", org: "nope", remove: true}} {
		if validate(o) == nil {
			t.Errorf("%+v: -remove without a valid -org was accepted", o)
		}
	}
	if err := validate(options{email: "a@b.co", org: org, remove: true}); err != nil {
		t.Errorf("plain -remove: %v", err)
	}
	if needsPassword(options{remove: true}) || needsPassword(options{join: true}) || !needsPassword(options{}) || !needsPassword(options{reset: true}) {
		t.Error("only create and -reset ask for a password")
	}
}

type removeFixture struct {
	db                       *sql.DB
	svc                      *auth.Service
	ctx                      context.Context
	orgA, orgB               uuid.UUID
	owner, other, solo, gone uuid.UUID
}

func newRemoveFixture(t *testing.T) removeFixture {
	t.Helper()
	db := testutil.NewDB(t)
	ctx := context.Background()
	s := auth.New(db)
	f := removeFixture{db: db, svc: s, ctx: ctx}
	var err error
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	f.orgA, err = s.CreateOrg(ctx, "A")
	must(err)
	f.orgB, err = s.CreateOrg(ctx, "B")
	must(err)
	user := func(email string) uuid.UUID {
		id, err := s.CreateUser(ctx, email, "password123")
		must(err)
		return id
	}
	f.owner, f.other, f.solo, f.gone = user("owner@b.co"), user("both@b.co"), user("solo@b.co"), user("none@b.co")
	must(s.AddMember(ctx, f.owner, f.orgA, auth.RoleOwner))
	must(s.AddMember(ctx, f.other, f.orgA, auth.RoleMember))
	must(s.AddMember(ctx, f.other, f.orgB, auth.RoleMember))
	must(s.AddMember(ctx, f.solo, f.orgA, auth.RoleMember))
	// Two tokens made by "solo" in A, one by the owner; one old token with no maker.
	for _, tk := range []struct {
		u    uuid.UUID
		name string
	}{{f.solo, "s1"}, {f.solo, "s2"}, {f.owner, "o1"}} {
		_, err := apitokens.Create(orgctx.WithUser(orgctx.With(ctx, f.orgA), tk.u), db, tk.name, true)
		must(err)
	}
	_, err = db.Exec(`INSERT INTO api_tokens (org_id, name, token_hash) VALUES ($1, 'old', 'h')`, f.orgA)
	must(err)
	return f
}

func TestRemoveTakesAccountOutOfTheOrg(t *testing.T) {
	f := newRemoveFixture(t)
	var out bytes.Buffer
	err := execute(f.ctx, f.svc, options{email: "SOLO@b.co", org: f.orgA.String(), remove: true}, "", time.Now(), &out)
	if err != nil {
		t.Fatal(err)
	}
	text := out.String()
	// Says what happened: removed, 2 tokens revoked, and that the account stays
	// but, with no other org, can no longer sign in.
	for _, want := range []string{"Removed", "2 API tokens revoked", "cannot sign in"} {
		if !strings.Contains(text, want) {
			t.Errorf("output lacks %q:\n%s", want, text)
		}
	}
	if _, err := f.svc.RoleIn(f.ctx, f.solo, f.orgA); err == nil {
		t.Error("solo is still in the org")
	}
	if _, err := f.svc.UserByEmail(f.ctx, "solo@b.co"); err != nil {
		t.Errorf("the account was deleted: %v", err)
	}

	// Someone with another org: removed here, still in the other.
	out.Reset()
	if err := execute(f.ctx, f.svc, options{email: "both@b.co", org: f.orgA.String(), remove: true}, "", time.Now(), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "0 API tokens revoked") || strings.Contains(out.String(), "cannot sign in") || !strings.Contains(out.String(), "1 other org") {
		t.Errorf("output for a person in another org:\n%s", out.String())
	}
	if role, err := f.svc.RoleIn(f.ctx, f.other, f.orgB); err != nil || role != auth.RoleMember {
		t.Errorf("the other org membership changed: %q %v", role, err)
	}
}

func TestRemoveRefusals(t *testing.T) {
	f := newRemoveFixture(t)
	run := func(email string, org uuid.UUID) error {
		return execute(f.ctx, f.svc, options{email: email, org: org.String(), remove: true}, "", time.Now(), &bytes.Buffer{})
	}
	live := func() (n int) {
		if err := f.db.QueryRow(`SELECT count(*) FROM api_tokens WHERE revoked_at IS NULL`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	// The only owner.
	if err := run("owner@b.co", f.orgA); !errors.Is(err, auth.ErrLastOwner) {
		t.Errorf("last owner: %v", err)
	}
	if _, err := f.svc.RoleIn(f.ctx, f.owner, f.orgA); err != nil {
		t.Error("the last owner was removed")
	}
	// An account that is not in this org (it is in none), and one in another org.
	for _, c := range []struct {
		email string
		org   uuid.UUID
	}{{"none@b.co", f.orgA}, {"solo@b.co", f.orgB}, {"owner@b.co", f.orgB}} {
		if err := run(c.email, c.org); !errors.Is(err, auth.ErrNotMember) {
			t.Errorf("%s in %s: %v, want ErrNotMember", c.email, c.org, err)
		}
	}
	if err := run("nobody@b.co", f.orgA); !errors.Is(err, auth.ErrNoUser) {
		t.Errorf("unknown account: %v", err)
	}
	if live() != 4 {
		t.Fatalf("a refused removal revoked tokens: %d live", live())
	}
	// With a second owner the first can go.
	if err := f.svc.AddMember(f.ctx, f.other, f.orgA, auth.RoleOwner); err != nil {
		t.Fatal(err)
	}
	if err := run("owner@b.co", f.orgA); err != nil {
		t.Errorf("one of two owners: %v", err)
	}
}
