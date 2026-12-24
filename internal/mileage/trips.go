// Package mileage holds the rules for business trips and mileage rates.
package mileage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"ledger/internal/apperr"
	"ledger/internal/clients"
	"ledger/internal/dates"
	"ledger/internal/orgctx"
)

// PageSize is how many trips one page of List holds.
const PageSize = 50

const (
	maxText = 500
	maxPage = 100_000
)

// Trip is one business drive. Miles is a plain decimal, as stored.
type Trip struct {
	ID          uuid.UUID
	DrivenOn    dates.Date
	Miles       string
	Origin      string
	Destination string
	Purpose     string
	ClientID    uuid.UUID
	Client      string
}

// TripInput is what the user enters. ClientID uuid.Nil means no client.
type TripInput struct {
	DrivenOn    dates.Date
	Miles       string
	Origin      string
	Destination string
	Purpose     string
	ClientID    uuid.UUID
}

// Page is one page of a year's trips, with totals for the whole year.
type Page struct {
	Items []Trip
	Count int
	Miles string
	Page  int
	Pages int
}

// Joins name the org from both sides: the SQL lint counts one filter per table.
const selectTrip = `
	SELECT t.id, t.driven_on, t.miles, t.origin, t.destination, t.purpose, t.client_id, COALESCE(c.name, '')
	FROM trips t LEFT JOIN clients c ON c.id = t.client_id AND c.org_id = t.org_id AND t.org_id = c.org_id`

func scanTrip(row interface{ Scan(...any) error }) (Trip, error) {
	var t Trip
	err := row.Scan(&t.ID, &t.DrivenOn, &t.Miles, &t.Origin, &t.Destination, &t.Purpose, &t.ClientID, &t.Client)
	return t, err
}

// Get returns one trip.
func Get(ctx context.Context, db *sql.DB, id uuid.UUID) (Trip, error) {
	org, err := orgctx.From(ctx)
	if err != nil {
		return Trip{}, err
	}
	t, err := scanTrip(db.QueryRowContext(ctx, selectTrip+` WHERE t.id = $1 AND t.org_id = $2`, id, org))
	if errors.Is(err, sql.ErrNoRows) {
		return Trip{}, apperr.ErrNotFound
	}
	if err != nil {
		return Trip{}, fmt.Errorf("get trip: %w", err)
	}
	return t, nil
}

// List returns one page of a year's trips, newest first.
func List(ctx context.Context, db *sql.DB, year, page int) (Page, error) {
	if year < 1900 || year > 9999 {
		return Page{}, apperr.Invalid("Enter a year, such as 2026.")
	}
	from, to := dates.New(year, 1, 1), dates.New(year, 12, 31)
	org, err := orgctx.From(ctx)
	if err != nil {
		return Page{}, err
	}
	p := Page{Page: min(max(page, 1), maxPage)}
	err = db.QueryRowContext(ctx, `
		SELECT count(*), COALESCE(sum(miles), 0)::numeric(20, 2)::text
		FROM trips WHERE org_id = $3 AND driven_on BETWEEN $1 AND $2`, from, to, org).Scan(&p.Count, &p.Miles)
	if err != nil {
		return Page{}, fmt.Errorf("total trips: %w", err)
	}
	p.Pages = max(1, (p.Count+PageSize-1)/PageSize)

	rows, err := db.QueryContext(ctx, selectTrip+`
		WHERE t.org_id = $5 AND t.driven_on BETWEEN $1 AND $2
		ORDER BY t.driven_on DESC, t.created_at DESC, t.id LIMIT $3 OFFSET $4`,
		from, to, PageSize, (p.Page-1)*PageSize, org)
	if err != nil {
		return Page{}, fmt.Errorf("list trips: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		t, err := scanTrip(rows)
		if err != nil {
			return Page{}, fmt.Errorf("list trips: %w", err)
		}
		p.Items = append(p.Items, t)
	}
	return p, rows.Err()
}

// Create adds a trip.
func Create(ctx context.Context, db *sql.DB, in TripInput) (uuid.UUID, error) {
	var id uuid.UUID
	if err := checkTrip(ctx, db, &in); err != nil {
		return id, err
	}
	org, err := orgctx.From(ctx)
	if err != nil {
		return id, err
	}
	err = db.QueryRowContext(ctx, `
		INSERT INTO trips (org_id, driven_on, miles, origin, destination, purpose, client_id)
		VALUES ($7, $1, $2, $3, $4, $5, $6) RETURNING id`,
		in.DrivenOn, in.Miles, in.Origin, in.Destination, in.Purpose, nullID(in.ClientID), org).Scan(&id)
	if err != nil {
		return id, fmt.Errorf("create trip: %w", err)
	}
	return id, nil
}

// Update replaces a trip's fields.
func Update(ctx context.Context, db *sql.DB, id uuid.UUID, in TripInput) error {
	if err := checkTrip(ctx, db, &in); err != nil {
		return err
	}
	org, err := orgctx.From(ctx)
	if err != nil {
		return err
	}
	res, err := db.ExecContext(ctx, `
		UPDATE trips SET driven_on = $2, miles = $3, origin = $4, destination = $5, purpose = $6, client_id = $7
		WHERE id = $1 AND org_id = $8`,
		id, in.DrivenOn, in.Miles, in.Origin, in.Destination, in.Purpose, nullID(in.ClientID), org)
	if err := affected(res, err); err != nil {
		return fmt.Errorf("update trip: %w", err)
	}
	return nil
}

// Delete removes a trip.
func Delete(ctx context.Context, db *sql.DB, id uuid.UUID) error {
	org, err := orgctx.From(ctx)
	if err != nil {
		return err
	}
	res, err := db.ExecContext(ctx, `DELETE FROM trips WHERE id = $1 AND org_id = $2`, id, org)
	if err := affected(res, err); err != nil {
		return fmt.Errorf("delete trip: %w", err)
	}
	return nil
}

var (
	milesRe = regexp.MustCompile(`^(\d{1,6}(\.\d{1,2})?|\.\d{1,2})$`)
	nonZero = regexp.MustCompile(`[1-9]`)
)

func checkTrip(ctx context.Context, db *sql.DB, in *TripInput) error {
	if err := cleanTrip(in); err != nil {
		return err
	}
	if in.ClientID != uuid.Nil {
		if _, err := clients.Get(ctx, db, in.ClientID); errors.Is(err, apperr.ErrNotFound) {
			return apperr.Invalid("Choose a client from the list.")
		} else if err != nil {
			return err
		}
	}
	return nil
}

// cleanTrip validates and trims the fields that need no database.
func cleanTrip(in *TripInput) error {
	if !validDate(in.DrivenOn) {
		return apperr.Invalid("Enter a date.")
	}
	in.Miles = strings.TrimSpace(in.Miles)
	if !milesRe.MatchString(in.Miles) || !nonZero.MatchString(in.Miles) {
		return apperr.Invalid("Miles must be more than zero, with up to 2 decimals.")
	}
	for _, f := range []struct {
		name  string
		value *string
	}{{"From", &in.Origin}, {"To", &in.Destination}, {"Purpose", &in.Purpose}} {
		s := strings.TrimSpace(*f.value)
		if !utf8.ValidString(s) || strings.ContainsRune(s, 0) {
			return apperr.Invalid(f.name + " has characters that can't be saved.")
		}
		if utf8.RuneCountInString(s) > maxText {
			return apperr.Invalid(fmt.Sprintf("%s is longer than %d characters.", f.name, maxText))
		}
		*f.value = s
	}
	return nil
}

// validDate rejects no date and years that are almost certainly typos.
func validDate(d dates.Date) bool {
	return !d.IsZero() && d.Time().Year() >= 1900 && d.Time().Year() <= 9999
}

func nullID(id uuid.UUID) any {
	if id == uuid.Nil {
		return nil
	}
	return id
}

// affected turns a write that matched no row into ErrNotFound.
func affected(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return apperr.ErrNotFound
	}
	return nil
}
