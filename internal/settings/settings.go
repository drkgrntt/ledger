// Package settings reads and writes the single business_settings row.
package settings

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
	_ "time/tzdata" // timezone names must resolve even without system zoneinfo

	"ledger/internal/apperr"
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

// Get returns the settings row.
func (s *Store) Get(ctx context.Context) (Settings, error) {
	var v Settings
	err := s.db.QueryRowContext(ctx, `
		SELECT name, address, email, next_invoice_number, payment_instructions, timezone, cutover_at
		FROM business_settings`).Scan(
		&v.Name, &v.Address, &v.Email, &v.NextInvoiceNumber, &v.PaymentInstructions, &v.Timezone, &v.CutoverAt)
	if err != nil {
		return Settings{}, fmt.Errorf("get settings: %w", err)
	}
	return v, nil
}

// Update saves everything except CutoverAt.
func (s *Store) Update(ctx context.Context, v Settings) error {
	v.Timezone = strings.TrimSpace(v.Timezone)
	// LoadLocation accepts "" and "Local", which mean "whatever the server is".
	if v.Timezone == "" || v.Timezone == "Local" {
		return apperr.Invalid("Choose a timezone, such as America/Chicago.")
	}
	if _, err := time.LoadLocation(v.Timezone); err != nil {
		return apperr.Invalid("Unknown timezone. Use a name such as America/Chicago.")
	}
	if v.NextInvoiceNumber < 1 {
		return apperr.Invalid("Next invoice number must be 1 or more.")
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE business_settings
		SET name = $1, address = $2, email = $3, next_invoice_number = $4,
		    payment_instructions = $5, timezone = $6`,
		v.Name, v.Address, v.Email, v.NextInvoiceNumber, v.PaymentInstructions, v.Timezone)
	if err != nil {
		return fmt.Errorf("update settings: %w", err)
	}
	return nil
}

// Location is the business timezone, used to decide what "today" is.
func (s *Store) Location(ctx context.Context) (*time.Location, error) {
	v, err := s.Get(ctx)
	if err != nil {
		return nil, err
	}
	loc, err := time.LoadLocation(v.Timezone)
	if err != nil {
		return nil, fmt.Errorf("stored timezone: %w", err)
	}
	return loc, nil
}
