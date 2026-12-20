package apitokens_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"ledger/internal/apitokens"
	"ledger/internal/apperr"
	"ledger/internal/testutil"
)

func TestTokens(t *testing.T) {
	db, ctx := testutil.NewDB(t), context.Background()
	for _, name := range []string{"", "  ", strings.Repeat("x", 101), "a\x00"} {
		if _, err := apitokens.Create(ctx, db, name, false); err == nil {
			t.Errorf("name %q accepted", name)
		}
	}

	secret, err := apitokens.Create(ctx, db, " laptop ", true)
	if err != nil {
		t.Fatal(err)
	}
	var stored int
	if err := db.QueryRow(`SELECT count(*) FROM api_tokens WHERE token_hash = $1`, secret).Scan(&stored); err != nil || stored != 0 {
		t.Fatalf("token stored in the clear: %d %v", stored, err)
	}

	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	used := func(at time.Time) time.Time {
		t.Helper()
		tok, err := apitokens.Authenticate(ctx, db, secret, at)
		if err != nil || tok.Name != "laptop" || !tok.CanWrite {
			t.Fatalf("authenticate: %+v %v", tok, err)
		}
		got, err := apitokens.Get(ctx, db, tok.ID)
		if err != nil {
			t.Fatal(err)
		}
		return *got.LastUsedAt
	}
	if got := used(now); !got.Equal(now) {
		t.Errorf("first use: %v", got)
	}
	if got := used(now.Add(time.Minute)); !got.Equal(now) {
		t.Errorf("written again too soon: %v", got)
	}
	if got := used(now.Add(time.Hour)); !got.Equal(now.Add(time.Hour)) {
		t.Errorf("not updated: %v", got)
	}

	for _, bad := range []string{"", "ledger_nope", secret + "x", strings.TrimPrefix(secret, "ledger_")} {
		if _, err := apitokens.Authenticate(ctx, db, bad, now); !errors.Is(err, apitokens.ErrNoToken) {
			t.Errorf("%q: %v", bad, err)
		}
	}

	list, err := apitokens.List(ctx, db)
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %v %v", list, err)
	}
	if err := apitokens.Revoke(ctx, db, list[0].ID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := apitokens.Authenticate(ctx, db, secret, now); !errors.Is(err, apitokens.ErrNoToken) {
		t.Errorf("revoked: %v", err)
	}
	if err := apitokens.Revoke(ctx, db, uuid.New(), now); !errors.Is(err, apperr.ErrNotFound) {
		t.Errorf("revoke unknown: %v", err)
	}
}
