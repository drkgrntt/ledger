// Package clients holds the client and project rules.
package clients

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"ledger/internal/apperr"
	"ledger/internal/orgctx"
)

// Client is someone who gets billed.
type Client struct {
	ID               uuid.UUID
	Name             string
	Contact          string
	Email            string
	Address          string
	DefaultRateCents int64
	ArchivedAt       *time.Time
}

// maxList is far above what one business has; it only bounds the query.
const maxList = 1000

const columns = `id, name, contact, email, address, default_rate_cents, archived_at`

func scan(row interface{ Scan(...any) error }) (Client, error) {
	var c Client
	err := row.Scan(&c.ID, &c.Name, &c.Contact, &c.Email, &c.Address, &c.DefaultRateCents, &c.ArchivedAt)
	return c, err
}

// Get returns one client, archived or not.
func Get(ctx context.Context, db *sql.DB, id uuid.UUID) (Client, error) {
	org, err := orgctx.From(ctx)
	if err != nil {
		return Client{}, err
	}
	c, err := scan(db.QueryRowContext(ctx, `SELECT `+columns+` FROM clients WHERE id = $1 AND org_id = $2`, id, org))
	if errors.Is(err, sql.ErrNoRows) {
		return Client{}, apperr.ErrNotFound
	}
	if err != nil {
		return Client{}, fmt.Errorf("get client: %w", err)
	}
	return c, nil
}

// List returns clients by name.
func List(ctx context.Context, db *sql.DB, includeArchived bool) ([]Client, error) {
	org, err := orgctx.From(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `
		SELECT `+columns+` FROM clients
		WHERE org_id = $3 AND ($1 OR archived_at IS NULL)
		ORDER BY lower(name), id
		LIMIT $2`, includeArchived, maxList, org)
	if err != nil {
		return nil, fmt.Errorf("list clients: %w", err)
	}
	defer rows.Close()
	var out []Client
	for rows.Next() {
		c, err := scan(rows)
		if err != nil {
			return nil, fmt.Errorf("list clients: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
