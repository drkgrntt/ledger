package settings_test

import (
	"strings"
	"testing"

	"ledger/internal/apperr"
	"ledger/internal/settings"
	"ledger/internal/testutil"
)

func TestGetUpdate(t *testing.T) {
	db := testutil.NewDB(t)
	ctx := testutil.OrgContext(t, db)
	s := settings.New(db)

	v, err := s.Get(ctx)
	if err != nil || v.Timezone != "America/Chicago" || v.NextInvoiceNumber != 1 || v.CutoverAt != nil {
		t.Fatalf("defaults: %+v, %v", v, err)
	}

	v.Name, v.Timezone, v.NextInvoiceNumber = "Acme", "Europe/London", 42
	if err := s.Update(ctx, v); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Get(ctx); got != v {
		t.Fatalf("got %+v", got)
	}
	if loc, err := s.Location(ctx); err != nil || loc.String() != "Europe/London" {
		t.Fatalf("location %v %v", loc, err)
	}

	for _, zone := range []string{"", "Local", "Mars/Olympus", "../etc/passwd"} {
		bad := v
		bad.Timezone = zone
		if _, ok := apperr.Message(s.Update(ctx, bad)); !ok {
			t.Errorf("timezone %q should be invalid", zone)
		}
	}
	bad := v
	bad.NextInvoiceNumber = 0
	if _, ok := apperr.Message(s.Update(ctx, bad)); !ok {
		t.Error("invoice number 0 should be invalid")
	}
	if got, _ := s.Get(ctx); got != v {
		t.Fatalf("rejected update changed the row: %+v", got)
	}
}

func TestUpdateValidation(t *testing.T) {
	db := testutil.NewDB(t)
	ctx := testutil.OrgContext(t, db)
	s := settings.New(db)
	v, err := s.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	v.Name, v.Address, v.Email, v.NextInvoiceNumber = " Acme ", "1 Main\r\nTown", "me@acme.test", 10
	if err := s.Update(ctx, v); err != nil {
		t.Fatal(err)
	}
	saved, _ := s.Get(ctx)
	if saved.Name != "Acme" || saved.Address != "1 Main\nTown" {
		t.Fatalf("not cleaned: %+v", saved)
	}
	for name, change := range map[string]func(*settings.Settings){
		"backwards":     func(v *settings.Settings) { v.NextInvoiceNumber = 9 },
		"huge number":   func(v *settings.Settings) { v.NextInvoiceNumber = 1 << 62 },
		"bad email":     func(v *settings.Settings) { v.Email = "nope" },
		"display email": func(v *settings.Settings) { v.Email = "Me <me@acme.test>" },
		"long name":     func(v *settings.Settings) { v.Name = strings.Repeat("x", 201) },
		"long address":  func(v *settings.Settings) { v.Address = strings.Repeat("x", 2001) },
	} {
		bad := saved
		change(&bad)
		if _, ok := apperr.Message(s.Update(ctx, bad)); !ok {
			t.Errorf("%s should be invalid", name)
		}
	}
	if got, _ := s.Get(ctx); got != saved {
		t.Fatalf("rejected update changed the row: %+v", got)
	}
}
