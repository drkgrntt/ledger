package settings_test

import (
	"context"
	"testing"

	"ledger/internal/apperr"
	"ledger/internal/settings"
	"ledger/internal/testutil"
)

func TestGetUpdate(t *testing.T) {
	ctx := context.Background()
	s := settings.New(testutil.NewDB(t))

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
