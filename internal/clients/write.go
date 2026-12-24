package clients

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"ledger/internal/apperr"
	"ledger/internal/orgctx"
)

// MaxRateCents keeps a typo from becoming a huge invoice and keeps
// hours x rate far from overflowing.
const MaxRateCents = 100_000_000 // $1,000,000.00 an hour

// Input is what the user can set on a client.
type Input struct {
	Name             string
	Contact          string
	Email            string
	Address          string
	DefaultRateCents int64
}

// text trims s and refuses what Postgres or a page cannot reasonably hold.
func text(label, s string, max int) (string, error) {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n"))
	if !utf8.ValidString(s) || strings.ContainsRune(s, 0) {
		return "", apperr.Invalid(label + " contains characters that cannot be saved.")
	}
	if utf8.RuneCountInString(s) > max {
		return "", apperr.Invalid(fmt.Sprintf("%s is too long (%d characters at most).", label, max))
	}
	return s, nil
}

func checkRate(cents int64) error {
	if cents < 0 || cents > MaxRateCents {
		return apperr.Invalid("Rate must be between 0 and 1,000,000.00.")
	}
	return nil
}

func (in Input) clean() (Input, error) {
	var err error
	if in.Name, err = text("Name", in.Name, 200); err != nil {
		return in, err
	}
	if in.Name == "" {
		return in, apperr.Invalid("Name is required.")
	}
	if in.Contact, err = text("Contact", in.Contact, 200); err != nil {
		return in, err
	}
	if in.Email, err = text("Email", in.Email, 200); err != nil {
		return in, err
	}
	// Only a shape check: invoices are mailed to this address.
	if in.Email != "" && (!strings.Contains(in.Email, "@") || strings.ContainsAny(in.Email, " \n\t")) {
		return in, apperr.Invalid("Enter one email address, or leave it empty.")
	}
	if in.Address, err = text("Address", in.Address, 1000); err != nil {
		return in, err
	}
	return in, checkRate(in.DefaultRateCents)
}

// Create adds a client.
func Create(ctx context.Context, db *sql.DB, in Input) (Client, error) {
	in, err := in.clean()
	if err != nil {
		return Client{}, err
	}
	org, err := orgctx.From(ctx)
	if err != nil {
		return Client{}, err
	}
	c, err := scan(db.QueryRowContext(ctx, `
		INSERT INTO clients (org_id, name, contact, email, address, default_rate_cents)
		VALUES ($6, $1, $2, $3, $4, $5) RETURNING `+columns,
		in.Name, in.Contact, in.Email, in.Address, in.DefaultRateCents, org))
	if err != nil {
		return Client{}, fmt.Errorf("create client: %w", err)
	}
	return c, nil
}

// Update saves a client, archived or not.
func Update(ctx context.Context, db *sql.DB, id uuid.UUID, in Input) error {
	in, err := in.clean()
	if err != nil {
		return err
	}
	org, err := orgctx.From(ctx)
	if err != nil {
		return err
	}
	return execOne(ctx, db, "update client", `
		UPDATE clients
		SET name = $2, contact = $3, email = $4, address = $5, default_rate_cents = $6
		WHERE id = $1 AND org_id = $7`,
		id, in.Name, in.Contact, in.Email, in.Address, in.DefaultRateCents, org)
}

// Archive hides a client from pickers. There is no delete.
func Archive(ctx context.Context, db *sql.DB, id uuid.UUID) error {
	org, err := orgctx.From(ctx)
	if err != nil {
		return err
	}
	return execOne(ctx, db, "archive client",
		`UPDATE clients SET archived_at = COALESCE(archived_at, now()) WHERE id = $1 AND org_id = $2`, id, org)
}

// Unarchive brings a client back.
func Unarchive(ctx context.Context, db *sql.DB, id uuid.UUID) error {
	org, err := orgctx.From(ctx)
	if err != nil {
		return err
	}
	return execOne(ctx, db, "unarchive client", `UPDATE clients SET archived_at = NULL WHERE id = $1 AND org_id = $2`, id, org)
}

// execOne runs a statement aimed at one row by id.
func execOne(ctx context.Context, db *sql.DB, what, query string, args ...any) error {
	res, err := db.ExecContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if n == 0 {
		return apperr.ErrNotFound
	}
	return nil
}
