package expenses_test

import (
	"context"
	"database/sql"
	"slices"
	"testing"

	"github.com/google/uuid"

	. "ledger/internal/expenses"
	"ledger/internal/orgctx"
	"ledger/internal/testutil"
)

// person makes an account and, when org is given, puts it in that org.
func person(t *testing.T, db *sql.DB, email string, org uuid.UUID) (id uuid.UUID) {
	t.Helper()
	if err := db.QueryRow(`INSERT INTO users (email, password_hash) VALUES ($1, 'x') RETURNING id`, email).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if org != uuid.Nil {
		if _, err := db.Exec(`INSERT INTO memberships (user_id, org_id, role) VALUES ($1, $2, 'member')`, id, org); err != nil {
			t.Fatal(err)
		}
	}
	return id
}

func orgOf(t *testing.T, ctx context.Context) uuid.UUID {
	t.Helper()
	org, err := orgctx.From(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return org
}

func TestPaidByAndOwed(t *testing.T) {
	t.Parallel()
	db, cat := setup(t)
	ctx := testutil.ContextOf(t, db)
	org := orgOf(t, ctx)
	sam := person(t, db, "sam@example.com", org)
	stranger := person(t, db, "stranger@example.com", uuid.Nil)

	payers, err := Payers(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, p := range payers {
		names = append(names, p.Name)
	}
	if !slices.Equal(names, []string{"owner", "sam"}) {
		t.Errorf("payers %v", names)
	}

	add := func(cents int64, change func(*Input)) uuid.UUID {
		t.Helper()
		in := valid(cat)
		in.AmountCents, in.TaxCents = cents, 0
		change(&in)
		id, err := Create(ctx, db, in)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	bySam := func(in *Input) { in.PaidBy = sam }
	first := add(5000, bySam)
	add(-1000, bySam)
	add(700, func(in *Input) { in.PaidBy, in.PaidBackOn = sam, day("2026-04-01") })
	add(900, func(*Input) {})

	got, err := Get(ctx, db, first)
	if err != nil || got.PaidBy != sam || got.PaidByName != "sam" || !got.PaidBackOn.IsZero() {
		t.Errorf("got %+v, %v", got, err)
	}
	owed := func(want ...Owed) {
		t.Helper()
		o, err := OwedByPerson(ctx, db)
		if err != nil || !slices.Equal(o, want) {
			t.Errorf("owed %v, %v; want %v", o, err, want)
		}
	}
	owed(Owed{"sam", 4000})

	in := valid(cat)
	in.PaidBy = stranger
	_, err = Create(ctx, db, in)
	wantInvalid(t, "a person outside the org", err)
	wantInvalid(t, "change to a person outside the org", Update(ctx, db, first, in))
	in = valid(cat)
	in.PaidBackOn = day("2026-04-01")
	_, err = Create(ctx, db, in)
	wantInvalid(t, "paid back with nobody to pay", err)

	// Someone who has left stays on their old expenses, but takes no new ones.
	if _, err := db.Exec(`DELETE FROM memberships WHERE user_id = $1 AND org_id = $2`, sam, org); err != nil {
		t.Fatal(err)
	}
	in = valid(cat)
	in.PaidBy = sam
	_, err = Create(ctx, db, in)
	wantInvalid(t, "new expense for someone who left", err)
	in.AmountCents, in.TaxCents = 5000, 0
	if err := Update(ctx, db, first, in); err != nil {
		t.Errorf("edit after they left: %v", err)
	}
	owed(Owed{"sam", 4000})

	// Another org sees none of it.
	var other uuid.UUID
	if err := db.QueryRow(`INSERT INTO orgs (name) VALUES ('Other') RETURNING id`).Scan(&other); err != nil {
		t.Fatal(err)
	}
	o, err := OwedByPerson(orgctx.With(context.Background(), other), db)
	if err != nil || len(o) != 0 {
		t.Errorf("another org is owed %v, %v", o, err)
	}
}
