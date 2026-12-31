// Package settings reads and writes the org's business_settings row.
package settings

import (
	"context"
	"database/sql"
	"fmt"
	"net/mail"
	"strings"
	"time"
	_ "time/tzdata" // timezone names must resolve even without system zoneinfo
	"unicode/utf8"

	"ledger/internal/apperr"
	"ledger/internal/dates"
	"ledger/internal/orgctx"
)

// Settings is the business profile.
type Settings struct {
	Name                string
	Address             string
	Email               string
	NextInvoiceNumber   int64
	PaymentInstructions string
	Timezone            string
	CutoverAt           *time.Time // read only here; set at import cutover
}

// Store is the settings data access.
type Store struct{ db *sql.DB }

func New(db *sql.DB) *Store { return &Store{db} }

// Get returns the org's settings row.
func (s *Store) Get(ctx context.Context) (Settings, error) {
	org, err := orgctx.From(ctx)
	if err != nil {
		return Settings{}, err
	}
	var v Settings
	err = s.db.QueryRowContext(ctx, `
		SELECT name, address, email, next_invoice_number, payment_instructions, timezone, cutover_at
		FROM business_settings WHERE org_id = $1`, org).Scan(
		&v.Name, &v.Address, &v.Email, &v.NextInvoiceNumber, &v.PaymentInstructions, &v.Timezone, &v.CutoverAt)
	if err != nil {
		return Settings{}, fmt.Errorf("get settings: %w", err)
	}
	return v, nil
}

const (
	maxNextNumber = 1_000_000_000_000
	maxShort      = 200
	maxLong       = 2000
)

// Update saves everything except CutoverAt. The next invoice number can only
// move forward, so a number is never handed out twice.
func (s *Store) Update(ctx context.Context, v Settings) error {
	v.Name, v.Email = strings.TrimSpace(v.Name), strings.TrimSpace(v.Email)
	v.Address, v.PaymentInstructions = cleanText(v.Address), cleanText(v.PaymentInstructions)
	v.Timezone = strings.TrimSpace(v.Timezone)
	// LoadLocation accepts "" and "Local", which mean "whatever the server is".
	if v.Timezone == "" || v.Timezone == "Local" {
		return apperr.Invalid("Choose a timezone, such as America/Chicago.")
	}
	if _, err := time.LoadLocation(v.Timezone); err != nil {
		return apperr.Invalid("Unknown timezone. Use a name such as America/Chicago.")
	}
	if v.NextInvoiceNumber < 1 || v.NextInvoiceNumber > maxNextNumber {
		return apperr.Invalid("Next invoice number must be between 1 and 1,000,000,000,000.")
	}
	if utf8.RuneCountInString(v.Name) > maxShort || utf8.RuneCountInString(v.Email) > maxShort {
		return apperr.Invalid("Name and email are limited to 200 characters.")
	}
	if utf8.RuneCountInString(v.Address) > maxLong || utf8.RuneCountInString(v.PaymentInstructions) > maxLong {
		return apperr.Invalid("Address and payment instructions are limited to 2000 characters.")
	}
	if v.Email != "" {
		if a, err := mail.ParseAddress(v.Email); err != nil || a.Address != v.Email {
			return apperr.Invalid("Enter a valid email address.")
		}
	}
	org, err := orgctx.From(ctx)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE business_settings
		SET name = $1, address = $2, email = $3, next_invoice_number = $4,
		    payment_instructions = $5, timezone = $6
		WHERE org_id = $7 AND next_invoice_number <= $4`,
		v.Name, v.Address, v.Email, v.NextInvoiceNumber, v.PaymentInstructions, v.Timezone, org)
	if err != nil {
		return fmt.Errorf("update settings: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("update settings: %w", err)
	}
	if n == 0 {
		return apperr.Invalid("Next invoice number cannot go backwards.")
	}
	return nil
}

// cleanText trims a textarea value and drops the CRs browsers send.
func cleanText(s string) string {
	return strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n"))
}

// Location is the timezone used to decide what "today" is and to show times: a
// web request's browser zone when it has one, else the business timezone.
func (s *Store) Location(ctx context.Context) (*time.Location, error) {
	v, err := s.Get(ctx)
	if err != nil {
		return nil, err
	}
	loc, err := time.LoadLocation(v.Timezone)
	if err != nil {
		return nil, fmt.Errorf("stored timezone: %w", err)
	}
	return dates.LocationOr(ctx, loc), nil
}
