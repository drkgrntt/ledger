package expenses

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"ledger/internal/orgctx"
)

// Vendor is who was paid.
type Vendor struct {
	ID   uuid.UUID
	Name string
}

// Vendors returns vendors by name.
func Vendors(ctx context.Context, db *sql.DB) ([]Vendor, error) {
	org, err := orgctx.From(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT id, name FROM vendors WHERE org_id = $2 ORDER BY lower(name), id LIMIT $1`, maxOptions, org)
	if err != nil {
		return nil, fmt.Errorf("list vendors: %w", err)
	}
	defer rows.Close()
	var out []Vendor
	for rows.Next() {
		var v Vendor
		if err := rows.Scan(&v.ID, &v.Name); err != nil {
			return nil, fmt.Errorf("list vendors: %w", err)
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// findOrCreateVendor matches names without regard to case. The schema has no
// unique index on the name, so a lock stops two writers both creating it.
func findOrCreateVendor(ctx context.Context, tx *sql.Tx, name string) (uuid.UUID, error) {
	var id uuid.UUID
	org, err := orgctx.From(ctx)
	if err != nil {
		return id, err
	}
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext('vendor:' || $2::text || ':' || lower($1)))`, name, org); err != nil {
		return id, fmt.Errorf("lock vendor: %w", err)
	}
	err = tx.QueryRowContext(ctx,
		`SELECT id FROM vendors WHERE org_id = $2 AND lower(name) = lower($1) ORDER BY created_at, id LIMIT 1`, name, org).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		err = tx.QueryRowContext(ctx, `INSERT INTO vendors (org_id, name) VALUES ($2, $1) RETURNING id`, name, org).Scan(&id)
	}
	if err != nil {
		return id, fmt.Errorf("find vendor: %w", err)
	}
	return id, nil
}
