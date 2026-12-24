package mileage_test

import (
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"ledger/internal/apperr"
	"ledger/internal/dates"
	. "ledger/internal/mileage"
	"ledger/internal/testutil"
)

func day(s string) dates.Date {
	d, err := dates.Parse(s)
	if err != nil {
		panic(err)
	}
	return d
}

func wantInvalid(t *testing.T, name string, err error) {
	t.Helper()
	if _, ok := apperr.Message(err); !ok {
		t.Errorf("%s: want a validation error, got %v", name, err)
	}
}

func trip(t *testing.T, db *sql.DB, on, miles string) uuid.UUID {
	t.Helper()
	id, err := Create(testutil.ContextOf(t, db), db, TripInput{DrivenOn: day(on), Miles: miles})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func rate(t *testing.T, db *sql.DB, from, cents string) uuid.UUID {
	t.Helper()
	id, err := CreateRate(testutil.ContextOf(t, db), db, RateInput{EffectiveFrom: day(from), CentsPerMile: cents})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestTrips(t *testing.T) {
	t.Parallel()
	db := testutil.NewDB(t)
	ctx := testutil.OrgContext(t, db)
	for _, miles := range []string{"", "0", "0.00", "-1", "1.234", "1e3", "abc", "1,000", "1000000", "NaN"} {
		_, err := Create(ctx, db, TripInput{DrivenOn: day("2026-01-01"), Miles: miles})
		wantInvalid(t, "miles "+miles, err)
	}
	for name, in := range map[string]TripInput{
		"no date":        {Miles: "1"},
		"unknown client": {DrivenOn: day("2026-01-01"), Miles: "1", ClientID: uuid.New()},
		"long purpose":   {DrivenOn: day("2026-01-01"), Miles: "1", Purpose: strings.Repeat("x", 501)},
		"nul":            {DrivenOn: day("2026-01-01"), Miles: "1", Origin: "\x00"},
	} {
		_, err := Create(ctx, db, in)
		wantInvalid(t, name, err)
	}

	id := trip(t, db, "2026-12-31", "10.5")
	trip(t, db, "2026-01-01", ".25")
	trip(t, db, "2025-12-31", "99")
	p, err := List(ctx, db, 2026, 1)
	if err != nil || p.Count != 2 || p.Miles != "10.75" || p.Items[0].ID != id {
		t.Errorf("list: %+v %v", p, err)
	}
	if p, _ := List(ctx, db, 2024, 1); p.Count != 0 || p.Miles != "0.00" || p.Pages != 1 {
		t.Errorf("empty year: %+v", p)
	}
	_, err = List(ctx, db, 0, 1)
	wantInvalid(t, "year", err)

	in := TripInput{DrivenOn: day("2026-02-02"), Miles: "3", Origin: " Home ", Destination: "Office", Purpose: "Visit"}
	if err := Update(ctx, db, id, in); err != nil {
		t.Fatal(err)
	}
	if got, _ := Get(ctx, db, id); got.Miles != "3.00" || got.Origin != "Home" || got.Purpose != "Visit" {
		t.Errorf("update: %+v", got)
	}
	if err := Delete(ctx, db, id); err != nil {
		t.Fatal(err)
	}
	for name, err := range map[string]error{"delete": Delete(ctx, db, id), "update": Update(ctx, db, id, in)} {
		if !errors.Is(err, apperr.ErrNotFound) {
			t.Errorf("%s missing: %v", name, err)
		}
	}
	if _, err := Get(ctx, db, id); !errors.Is(err, apperr.ErrNotFound) {
		t.Errorf("get missing: %v", err)
	}
}

func TestRates(t *testing.T) {
	t.Parallel()
	db := testutil.NewDB(t)
	ctx := testutil.OrgContext(t, db)
	if r, err := Rates(ctx, db); err != nil || len(r) != 0 {
		t.Fatalf("no rate may be seeded: %v %v", r, err)
	}
	for _, cents := range []string{"", "0", "-1", "1.2345", "10000", "x"} {
		_, err := CreateRate(ctx, db, RateInput{EffectiveFrom: day("2026-01-01"), CentsPerMile: cents})
		wantInvalid(t, "rate "+cents, err)
	}
	_, err := CreateRate(ctx, db, RateInput{CentsPerMile: "1"})
	wantInvalid(t, "no date", err)

	a := rate(t, db, "2026-01-01", "67.125")
	b := rate(t, db, "2026-07-01", "70")
	_, err = CreateRate(ctx, db, RateInput{EffectiveFrom: day("2026-01-01"), CentsPerMile: "1"})
	wantInvalid(t, "duplicate", err)
	wantInvalid(t, "duplicate on update", UpdateRate(ctx, db, b, RateInput{EffectiveFrom: day("2026-01-01"), CentsPerMile: "1"}))
	if r, _ := GetRate(ctx, db, a); r.CentsPerMile != "67.125" {
		t.Errorf("rate: %+v", r)
	}
	if err := DeleteRate(ctx, db, a); err != nil {
		t.Fatal(err)
	}
	for name, err := range map[string]error{
		"delete": DeleteRate(ctx, db, a),
		"update": UpdateRate(ctx, db, a, RateInput{EffectiveFrom: day("2026-02-01"), CentsPerMile: "1"}),
	} {
		if !errors.Is(err, apperr.ErrNotFound) {
			t.Errorf("%s missing: %v", name, err)
		}
	}
}

func TestDeduct(t *testing.T) {
	t.Parallel()
	db := testutil.NewDB(t)
	ctx := testutil.OrgContext(t, db)
	deduct := func() Deduction {
		t.Helper()
		d, err := Deduct(ctx, db, day("2026-01-01"), day("2026-12-31"))
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	if d := deduct(); d.TotalCents != 0 || d.HasUnrated {
		t.Errorf("empty: %+v", d)
	}
	trip(t, db, "2026-01-01", "4")
	if d := deduct(); d.TotalCents != 0 || !d.HasUnrated || d.UnratedMiles != "4.00" {
		t.Errorf("no rates: %+v", d)
	}

	rate(t, db, "2026-02-01", "0.5")
	rate(t, db, "2026-07-01", "1.005")
	// Three 0.33 mile trips: rounded once, 0.99 x 0.5 = 0.495 -> 0. Rounding
	// each trip would also give 0, so use a second rate to check half up.
	trip(t, db, "2026-02-01", "0.33")
	trip(t, db, "2026-03-01", "0.33")
	trip(t, db, "2026-06-30", "0.33")
	trip(t, db, "2026-07-01", "100") // 100.5 -> 101
	trip(t, db, "2027-01-01", "500") // outside the range
	d := deduct()
	if d.TotalCents != 101 || len(d.Rates) != 2 || d.UnratedMiles != "4.00" {
		t.Fatalf("%+v", d)
	}
	if r := d.Rates[0]; r.Miles != "0.99" || r.AmountCents != 0 || r.CentsPerMile != "0.500" {
		t.Errorf("first rate: %+v", r)
	}
	if r := d.Rates[1]; r.Miles != "100.00" || r.AmountCents != 101 {
		t.Errorf("second rate: %+v", r)
	}

	// Per rate, not per trip: 0.99 + 0.01 = 1.00 mile x 0.5 = 0.5 -> 1.
	trip(t, db, "2026-04-01", "0.01")
	if d := deduct(); d.Rates[0].AmountCents != 1 || d.TotalCents != 102 {
		t.Errorf("round once per rate: %+v", d)
	}

	_, err := Deduct(ctx, db, day("2026-02-01"), day("2026-01-01"))
	wantInvalid(t, "reversed", err)
}
