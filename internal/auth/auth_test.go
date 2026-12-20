package auth_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"ledger/internal/apperr"
	"ledger/internal/auth"
	"ledger/internal/testutil"
)

func TestUsers(t *testing.T) {
	ctx := context.Background()
	db := testutil.NewDB(t)
	s := auth.New(db)
	count := func(table string) (n int) {
		if err := db.QueryRow("SELECT count(*) FROM " + table).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	for _, c := range [][2]string{
		{"nope", "password123"}, {"Name <a@b.co>", "password123"},
		{"a@b.co", "short"}, {"a@b.co", strings.Repeat("x", 73)},
	} {
		if _, ok := apperr.Message(s.UpsertUser(ctx, c[0], c[1])); !ok {
			t.Errorf("UpsertUser(%q, %d bytes) should be invalid", c[0], len(c[1]))
		}
	}

	long := strings.Repeat("x", 72)
	if err := s.UpsertUser(ctx, "a@b.co", long); err != nil {
		t.Fatal(err)
	}
	id, err := s.Authenticate(ctx, "A@B.co", long)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range [][2]string{{"a@b.co", "wrong-password"}, {"x@b.co", long}, {"a@b.co", long + "y"}, {"", ""}} {
		if _, err := s.Authenticate(ctx, c[0], c[1]); !errors.Is(err, auth.ErrBadLogin) {
			t.Errorf("Authenticate(%q): %v", c[0], err)
		}
	}

	if _, err := s.CreateSession(ctx, id, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertUser(ctx, "new@b.co", "password456"); err != nil {
		t.Fatal(err)
	}
	if count("users") != 1 || count("sessions") != 0 {
		t.Fatalf("users=%d sessions=%d", count("users"), count("sessions"))
	}
	if _, err := s.Authenticate(ctx, "a@b.co", long); !errors.Is(err, auth.ErrBadLogin) {
		t.Error("old login still works")
	}
	if _, err := s.Authenticate(ctx, "new@b.co", "password456"); err != nil {
		t.Error(err)
	}
}

func TestSessions(t *testing.T) {
	ctx := context.Background()
	s := auth.New(testutil.NewDB(t))
	if err := s.UpsertUser(ctx, "a@b.co", "password123"); err != nil {
		t.Fatal(err)
	}
	id, err := s.Authenticate(ctx, "a@b.co", "password123")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	old, err := s.CreateSession(ctx, id, start)
	if err != nil {
		t.Fatal(err)
	}
	live := func(token string, at time.Time) bool {
		_, err := s.FindSession(ctx, token, at)
		if err != nil && !errors.Is(err, auth.ErrNoSession) {
			t.Fatal(err)
		}
		return err == nil
	}
	if !live(old, start) || live("", start) || live("forged", start) || live(old, start.Add(auth.SessionLifetime)) {
		t.Fatal("lookup")
	}

	v, _ := s.FindSession(ctx, old, start)
	if v.NeedsRotation(old, start.Add(23*time.Hour)) {
		t.Fatal("rotated too early")
	}
	day := start.Add(24 * time.Hour)
	if !v.NeedsRotation(old, day) {
		t.Fatal("should rotate")
	}
	fresh, ok, err := s.RotateSession(ctx, v, day)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	// A second request holding the stale session loses the race quietly.
	if _, ok, err := s.RotateSession(ctx, v, day); err != nil || ok {
		t.Fatal("double rotation", ok, err)
	}
	if !live(fresh, day) || !live(old, day.Add(4*time.Minute)) || live(old, day.Add(auth.SessionOverlap)) {
		t.Fatal("overlap")
	}
	prev, _ := s.FindSession(ctx, old, day)
	if prev.NeedsRotation(old, day.Add(48*time.Hour)) {
		t.Fatal("previous token must not rotate")
	}
	if !live(fresh, start.Add(auth.SessionLifetime+time.Hour)) {
		t.Fatal("rotation should extend the session")
	}

	if err := s.DeleteSession(ctx, old); err != nil || live(fresh, day) {
		t.Fatal("logout with previous token should end the session", err)
	}

	if _, err := s.CreateSession(ctx, id, start); err != nil {
		t.Fatal(err)
	}
	keep, err := s.CreateSession(ctx, id, day)
	if err != nil {
		t.Fatal(err)
	}
	n, err := s.PruneSessions(ctx, start.Add(auth.SessionLifetime))
	if err != nil || n != 1 || !live(keep, day) {
		t.Fatal("prune", n, err)
	}
}
