// Package importer holds what every importing domain function shares: the
// handle it writes through and the way it reports what happened.
package importer

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"ledger/internal/orgctx"
)

// FreshBooks is the source name stored on imported rows.
const FreshBooks = "freshbooks"

// DBTX is satisfied by *sql.DB and *sql.Tx. Imports pass a transaction so a dry
// run can roll everything back.
type DBTX interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// Outcome is what an import did to one record.
type Outcome int

const (
	Created Outcome = iota + 1
	Updated
	Unchanged
)

func (o Outcome) String() string {
	switch o {
	case Created:
		return "created"
	case Updated:
		return "updated"
	}
	return "unchanged"
}

// Worse is the more significant of two outcomes (created > updated > unchanged),
// for a record made of several rows.
func Worse(a, b Outcome) Outcome {
	if a == 0 || (b != 0 && b < a) {
		return b
	}
	return a
}

// Upsert runs query, which must be an INSERT ... ON CONFLICT (org_id, source,
// external_id) DO UPDATE ... WHERE <something differs> RETURNING id, (xmax = 0),
// and which sets org_id from the context's org. No returned row means the
// stored record already matched, so the id is looked up from table (a
// constant, never user input) in the same org.
func Upsert(ctx context.Context, db DBTX, table, source, externalID, query string, args ...any) (uuid.UUID, Outcome, error) {
	org, err := orgctx.From(ctx)
	if err != nil {
		return uuid.Nil, 0, err
	}
	var id uuid.UUID
	var inserted bool
	err = db.QueryRowContext(ctx, query, args...).Scan(&id, &inserted)
	switch {
	case err == nil && inserted:
		return id, Created, nil
	case err == nil:
		return id, Updated, nil
	case errors.Is(err, sql.ErrNoRows):
		err = db.QueryRowContext(ctx,
			`SELECT id FROM `+table+` WHERE org_id = $3 AND source = $1 AND external_id = $2`, source, externalID, org).Scan(&id)
		if err != nil {
			return uuid.Nil, 0, fmt.Errorf("find unchanged %s: %w", table, err)
		}
		return id, Unchanged, nil
	}
	return uuid.Nil, 0, err
}

// JSON is raw as a value for a jsonb column: NULL when empty.
func JSON(raw []byte) any {
	if len(raw) == 0 {
		return nil
	}
	return string(raw)
}
