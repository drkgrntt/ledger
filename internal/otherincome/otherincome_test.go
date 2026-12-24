package otherincome

import (
	"testing"

	"ledger/internal/apperr"
	"ledger/internal/dates"
	"ledger/internal/testutil"
)

func TestCreateAndList(t *testing.T) {
	t.Parallel()
	db := testutil.NewDB(t)
	ctx := testutil.OrgContext(t, db)
	in := Input{ReceivedOn: dates.New(2026, 3, 1), AmountCents: 12345, Payer: " Acme ", Category: "other", Method: "Check"}
	if _, err := Create(ctx, db, in); err != nil {
		t.Fatal(err)
	}
	if _, err := Create(ctx, db, Input{ReceivedOn: dates.New(2026, 4, 1), AmountCents: 500}); err != nil {
		t.Fatal(err)
	}
	items, total, err := List(ctx, db, dates.New(2026, 1, 1), dates.New(2026, 3, 31), 10)
	if err != nil || len(items) != 1 || total != 12345 {
		t.Fatalf("got %d items, total %d, err %v", len(items), total, err)
	}
	if items[0].Payer != "Acme" {
		t.Errorf("payer not trimmed: %q", items[0].Payer)
	}
}

func TestValidation(t *testing.T) {
	t.Parallel()
	db := testutil.NewDB(t)
	ctx := testutil.OrgContext(t, db)
	for name, in := range map[string]Input{
		"no date":     {AmountCents: 100},
		"zero amount": {ReceivedOn: dates.New(2026, 1, 1)},
		"year 206":    {ReceivedOn: dates.New(206, 1, 1), AmountCents: 100},
	} {
		if _, err := Create(ctx, db, in); err == nil {
			t.Errorf("%s: accepted", name)
		} else if _, ok := apperr.Message(err); !ok {
			t.Errorf("%s: not a user-facing error: %v", name, err)
		}
	}
}

func TestImportIsIdempotent(t *testing.T) {
	t.Parallel()
	db := testutil.NewDB(t)
	ctx := testutil.OrgContext(t, db)
	in := Input{ReceivedOn: dates.New(2026, 5, 5), AmountCents: 999, Payer: "Test Bank"}
	for i, want := range []bool{true, false, false} {
		got, err := Import(ctx, db, in, "freshbooks", "77", []byte(`{"incomeid":77}`))
		if err != nil || got != want {
			t.Fatalf("run %d: created=%v err=%v, want %v", i, got, err, want)
		}
	}
	if _, err := Import(ctx, db, in, "", "77", nil); err == nil {
		t.Error("import without a source accepted")
	}
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM other_income`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("rows = %d, err %v", n, err)
	}
}
