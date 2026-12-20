package dates_test

import (
	"testing"
	"time"

	"ledger/internal/dates"
	"ledger/internal/testutil"
)

func TestParse(t *testing.T) {
	d, err := dates.Parse("2024-02-29")
	if err != nil || d.String() != "2024-02-29" || d != dates.New(2024, time.February, 29) {
		t.Fatalf("got %v, %v", d, err)
	}
	if d.AddDays(1).String() != "2024-03-01" || !d.Before(d.AddDays(1)) {
		t.Fatal("arithmetic")
	}
	for _, bad := range []string{"", "2025-02-29", "2025-13-01", "25-01-01", "2025-01-01T00:00:00Z", "0000-01-01", "0226-12-19", "1899-12-31", "2101-01-01"} {
		if _, err := dates.Parse(bad); err == nil {
			t.Errorf("Parse(%q) should fail", bad)
		}
	}
}

func TestToday(t *testing.T) {
	now := time.Date(2026, 1, 1, 3, 0, 0, 0, time.UTC)
	chicago, err := time.LoadLocation("America/Chicago")
	if err != nil {
		t.Fatal(err)
	}
	if got := dates.Today(now, chicago).String(); got != "2025-12-31" {
		t.Errorf("Chicago: %s", got)
	}
	if got := dates.Today(now, time.UTC).String(); got != "2026-01-01" {
		t.Errorf("UTC: %s", got)
	}
}

func TestDatabaseRoundTripDoesNotShift(t *testing.T) {
	db := testutil.NewDB(t)
	db.SetMaxOpenConns(1) // so SET TimeZone applies to the query
	for _, zone := range []string{"Pacific/Kiritimati", "Pacific/Pago_Pago"} {
		if _, err := db.Exec("SET TimeZone = '" + zone + "'"); err != nil {
			t.Fatal(err)
		}
		in := dates.New(2026, time.January, 1)
		var out, null dates.Date
		var text string
		err := db.QueryRow(`SELECT $1::date, ($1::date)::text, $2::date`, in, dates.Date{}).Scan(&out, &text, &null)
		if err != nil {
			t.Fatal(err)
		}
		if out != in || text != "2026-01-01" || !null.IsZero() {
			t.Errorf("%s: out=%v text=%s null=%v", zone, out, text, null)
		}
	}
}
