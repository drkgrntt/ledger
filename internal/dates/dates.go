// Package dates is for calendar dates with no time or timezone, matching the
// Postgres date type.
package dates

import (
	"database/sql/driver"
	"fmt"
	"time"
)

const layout = "2006-01-02"

// Date is a calendar day. The zero value means "no date" and is stored as NULL.
// Dates are comparable with ==.
type Date struct{ t time.Time } // always midnight UTC, or zero

// New normalizes out-of-range values the way time.Date does.
func New(year int, month time.Month, day int) Date {
	return Date{time.Date(year, month, day, 0, 0, 0, 0, time.UTC)}
}

// Of is the calendar day t falls on in t's own location.
func Of(t time.Time) Date { return New(t.Date()) }

// Today is the calendar day of now as seen in loc.
func Today(now time.Time, loc *time.Location) Date { return Of(now.In(loc)) }

// Years outside this range are typos, such as 0226, which would silently fall
// outside every report.
const minYear, maxYear = 1900, 2100

// Parse reads "2006-01-02".
func Parse(s string) (Date, error) {
	t, err := time.Parse(layout, s)
	if err != nil || t.Year() < minYear || t.Year() > maxYear {
		return Date{}, fmt.Errorf("dates: %q is not a YYYY-MM-DD date", s)
	}
	return Of(t), nil
}

// String is "2006-01-02", or "" for the zero Date.
func (d Date) String() string {
	if d.IsZero() {
		return ""
	}
	return d.t.Format(layout)
}

func (d Date) IsZero() bool       { return d == Date{} }
func (d Date) Time() time.Time    { return d.t }
func (d Date) AddDays(n int) Date { return Date{d.t.AddDate(0, 0, n)} }
func (d Date) Before(o Date) bool { return d.t.Before(o.t) }
func (d Date) After(o Date) bool  { return d.t.After(o.t) }
func (d Date) Compare(o Date) int { return d.t.Compare(o.t) }

// Value sends text, so no timezone conversion can move the day.
func (d Date) Value() (driver.Value, error) {
	if d.IsZero() {
		return nil, nil
	}
	return d.String(), nil
}

// Scan accepts what pgx returns for a date column.
func (d *Date) Scan(src any) error {
	switch v := src.(type) {
	case nil:
		*d = Date{}
	case time.Time:
		*d = Of(v)
	case string:
		p, err := Parse(v)
		if err != nil {
			return err
		}
		*d = p
	default:
		return fmt.Errorf("dates: cannot scan %T", src)
	}
	return nil
}
