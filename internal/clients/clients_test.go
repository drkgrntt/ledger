package clients_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"ledger/internal/apperr"
	"ledger/internal/clients"
	"ledger/internal/testutil"
)

func TestReads(t *testing.T) {
	ctx, db := context.Background(), testutil.NewDB(t)
	if _, err := db.ExecContext(ctx,
		`INSERT INTO clients (name, archived_at) VALUES ('beta', NULL), ('Alpha', NULL), ('Gone', now())`); err != nil {
		t.Fatal(err)
	}

	active, err := clients.List(ctx, db, false)
	if err != nil || len(active) != 2 || active[0].Name != "Alpha" {
		t.Fatalf("active: %v %v", active, err)
	}
	all, err := clients.List(ctx, db, true)
	if err != nil || len(all) != 3 {
		t.Fatalf("all: %v %v", all, err)
	}
	if got, err := clients.Get(ctx, db, active[0].ID); err != nil || got.Name != "Alpha" {
		t.Errorf("get: %v %v", got, err)
	}
	if _, err := clients.Get(ctx, db, uuid.New()); !errors.Is(err, apperr.ErrNotFound) {
		t.Errorf("missing: %v", err)
	}
}
