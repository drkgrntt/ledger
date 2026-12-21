package freshbooks

import (
	"context"
	"strings"
	"testing"
	"time"

	"ledger/internal/testutil"
)

const mileageCSV = `"Time Period","2024-01-01 to 2024-12-31"
"Tax Code","IRS"

"Start Date (UTC)","End Date (UTC)","Category","Start Location","End Location","Mileage","Mileage Deduction ($)","Notes","Team Member"
"2024-04-14T15:00Z","2024-04-14T15:20Z","business","1 Main St, Town, MO 1 ","2 Park Rd, City, MO 2","11.11","$7.44","","Someone"
"2024-04-15T02:30Z","2024-04-15T02:50Z","business","2 Park Rd, City, MO 2","1 Main St, Town, MO 1","3.50","$2.35","Client dinner","Someone"
"Subtotal","","","","","14.61 miles"
"Business Total","","","","","14.61 miles","$9.79"
`

func TestParseMileage(t *testing.T) {
	loc, _ := time.LoadLocation("America/Chicago")
	trips, err := ParseMileage(strings.NewReader(mileageCSV), loc)
	if err != nil {
		t.Fatal(err)
	}
	if len(trips) != 2 {
		t.Fatalf("got %d trips", len(trips))
	}
	// 02:30 UTC on the 15th is the evening of the 14th in Chicago.
	if got := trips[1].Input.DrivenOn.String(); got != "2024-04-14" {
		t.Errorf("local date %s", got)
	}
	if trips[0].Input.Miles != "11.11" || trips[1].Input.Purpose != "Client dinner" || trips[0].Input.Origin != "1 Main St, Town, MO 1" {
		t.Errorf("fields: %+v", trips)
	}
	if trips[0].ExternalID == trips[1].ExternalID || trips[0].ExternalID == "" {
		t.Error("external ids must be distinct and set")
	}
}

func TestParseMileageRejects(t *testing.T) {
	loc := time.UTC
	for name, edit := range map[string][2]string{
		"personal trip":     {`"business"`, `"personal"`},
		"bad miles":         {`"11.11"`, `"twelve"`},
		"subtotal mismatch": {`"14.61 miles"`, `"15.00 miles"`},
		"zero miles":        {`"3.50"`, `"0.00"`},
	} {
		if _, err := ParseMileage(strings.NewReader(strings.Replace(mileageCSV, edit[0], edit[1], 1)), loc); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if _, err := ParseMileage(strings.NewReader("a,b\n1,2\n"), loc); err == nil {
		t.Error("a file without the mileage header accepted")
	}
}

func TestImportMileageIdempotent(t *testing.T) {
	db := testutil.NewDB(t)
	ctx := context.Background()
	trips, err := ParseMileage(strings.NewReader(mileageCSV), time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []int{2, 0} {
		rep, err := RunMileage(ctx, db, trips, true)
		if err != nil {
			t.Fatal(err)
		}
		if got := rep.Tallies[0].Created; got != want {
			t.Errorf("run %d created %d, want %d", i, got, want)
		}
	}
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM trips WHERE source = 'freshbooks'`).Scan(&n); err != nil || n != 2 {
		t.Errorf("trips %d %v", n, err)
	}
	// A dry run writes nothing.
	more := strings.Replace(mileageCSV, "3.50", "4.50", 1)
	more = strings.Replace(more, "15.62", "16.62", 1)
	extra, _ := ParseMileage(strings.NewReader(more), time.UTC)
	if _, err := RunMileage(ctx, db, extra, false); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT count(*) FROM trips`).Scan(&n); err != nil || n != 2 {
		t.Errorf("dry run wrote: %d %v", n, err)
	}
}
