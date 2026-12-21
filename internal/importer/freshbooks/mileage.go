package freshbooks

import (
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"ledger/internal/dates"
	"ledger/internal/importer"
	"ledger/internal/mileage"
	"ledger/internal/settings"
)

// ResTrips is the mileage line of the report.
const ResTrips = "trips"

// MileageTrip is one row of FreshBooks' Mileage Tracking Report. ExternalID is
// built from the start, end and miles, because the report has no id.
type MileageTrip struct {
	ExternalID string
	Input      mileage.TripInput
	Raw        []byte
}

var mileageHeader = []string{"Start Date (UTC)", "End Date (UTC)", "Category", "Start Location", "End Location", "Mileage"}

// ParseMileage reads one Mileage Tracking Report CSV. Dates in the file are UTC;
// each trip lands on its date in loc. A category other than business, a bad
// mileage, or a subtotal that differs from the trips is an error.
func ParseMileage(r io.Reader, loc *time.Location) ([]MileageTrip, error) {
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1
	var col map[string]int
	var trips []MileageTrip
	var sumCents, subtotalCents int64
	haveSubtotal := false
	for {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("mileage csv: %w", err)
		}
		if col == nil {
			if len(rec) > 0 && rec[0] == mileageHeader[0] {
				col = map[string]int{}
				for i, h := range rec {
					col[h] = i
				}
				for _, h := range mileageHeader {
					if _, ok := col[h]; !ok {
						return nil, fmt.Errorf("mileage csv: column %q is missing", h)
					}
				}
			}
			continue
		}
		get := func(h string) string {
			if i, ok := col[h]; ok && i < len(rec) {
				return strings.TrimSpace(rec[i])
			}
			return ""
		}
		if len(rec) == 0 || strings.TrimSpace(strings.Join(rec, "")) == "" {
			continue
		}
		if label := get("Start Date (UTC)"); label == "Subtotal" || label == "Business Total" {
			// "Subtotal","","","","","14.61 miles" and a "Business Total" row
			var s string
			for _, f := range rec[1:] {
				if strings.HasSuffix(strings.TrimSpace(f), "miles") {
					s = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(f), "miles"))
				}
			}
			c, err := milesToHundredths(s)
			if err != nil {
				return nil, errors.New("mileage csv: the subtotal row is not readable")
			}
			if haveSubtotal && c != subtotalCents {
				return nil, errors.New("mileage csv: the Subtotal and Business Total rows disagree")
			}
			subtotalCents, haveSubtotal = c, true
			continue
		}
		start, err := time.Parse("2006-01-02T15:04Z", get("Start Date (UTC)"))
		if err != nil {
			return nil, fmt.Errorf("mileage csv: row %d: start date is not readable", len(trips)+1)
		}
		if cat := strings.ToLower(get("Category")); cat != "business" {
			return nil, fmt.Errorf("mileage csv: row %d: category %q is not business", len(trips)+1, cat)
		}
		miles := get("Mileage")
		h, err := milesToHundredths(miles)
		if err != nil || h <= 0 {
			return nil, fmt.Errorf("mileage csv: row %d: miles must be more than zero", len(trips)+1)
		}
		sumCents += h
		raw := map[string]string{}
		for k, i := range col {
			if i < len(rec) {
				raw[k] = rec[i]
			}
		}
		rawJSON, _ := json.Marshal(raw)
		trips = append(trips, MileageTrip{
			ExternalID: strings.Join([]string{get("Start Date (UTC)"), get("End Date (UTC)"), miles}, "|"),
			Input: mileage.TripInput{
				DrivenOn:    dates.Of(start.In(loc)),
				Miles:       miles,
				Origin:      get("Start Location"),
				Destination: get("End Location"),
				Purpose:     get("Notes"),
			},
			Raw: rawJSON,
		})
	}
	if col == nil {
		return nil, errors.New("mileage csv: no header row found; is this the Mileage Tracking Report?")
	}
	if haveSubtotal && subtotalCents != sumCents {
		return nil, fmt.Errorf("mileage csv: trips add up to %d.%02d miles but the file's subtotal says %d.%02d", sumCents/100, sumCents%100, subtotalCents/100, subtotalCents%100)
	}
	seen := map[string]bool{}
	for _, t := range trips {
		if seen[t.ExternalID] {
			return nil, errors.New("mileage csv: two trips share the same start, end and miles")
		}
		seen[t.ExternalID] = true
	}
	return trips, nil
}

// milesToHundredths parses "11.11" without floats.
func milesToHundredths(s string) (int64, error) {
	whole, frac, _ := strings.Cut(s, ".")
	if whole == "" && frac == "" || len(frac) > 2 {
		return 0, errors.New("bad miles")
	}
	var n int64
	for _, part := range []string{whole, (frac + "00")[:2]} {
		for _, c := range part {
			if c < '0' || c > '9' {
				return 0, errors.New("bad miles")
			}
		}
	}
	for _, c := range whole + (frac + "00")[:2] {
		n = n*10 + int64(c-'0')
		if n > 1<<40 {
			return 0, errors.New("bad miles")
		}
	}
	return n, nil
}

// RunMileage imports trips in one transaction: committed with apply, rolled
// back otherwise. It refuses once cutover is marked.
func RunMileage(ctx context.Context, db *sql.DB, trips []MileageTrip, apply bool) (*Report, error) {
	cfg, err := settings.New(db).Get(ctx)
	if err != nil {
		return nil, err
	}
	if cfg.CutoverAt != nil {
		return nil, ErrCutover
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	rep := &Report{}
	for _, t := range trips {
		created, err := mileage.Import(ctx, tx, t.Input, importer.FreshBooks, t.ExternalID, t.Raw)
		if err != nil {
			return nil, fmt.Errorf("trip on %s: %w", t.Input.DrivenOn, err)
		}
		if created {
			rep.count(ResTrips, importer.Created)
		} else {
			rep.count(ResTrips, importer.Unchanged)
		}
	}
	if len(trips) == 0 {
		rep.tally(ResTrips)
	}
	if apply {
		if err := tx.Commit(); err != nil {
			return nil, fmt.Errorf("commit: %w", err)
		}
		rep.Applied = true
	}
	return rep, nil
}
