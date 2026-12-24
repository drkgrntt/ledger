package expenses

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"ledger/internal/apperr"
	"ledger/internal/orgctx"
)

// Category groups expenses for tax prep.
type Category struct {
	ID            uuid.UUID
	Name          string
	ScheduleCLine string
}

// CategoryInput is what the user enters.
type CategoryInput struct {
	Name          string
	ScheduleCLine string
}

// Categories returns categories by name.
func Categories(ctx context.Context, db *sql.DB) ([]Category, error) {
	org, err := orgctx.From(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx,
		`SELECT id, name, schedule_c_line FROM categories WHERE org_id = $2 ORDER BY lower(name), id LIMIT $1`, maxOptions, org)
	if err != nil {
		return nil, fmt.Errorf("list categories: %w", err)
	}
	defer rows.Close()
	var out []Category
	for rows.Next() {
		var c Category
		if err := rows.Scan(&c.ID, &c.Name, &c.ScheduleCLine); err != nil {
			return nil, fmt.Errorf("list categories: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// GetCategory returns one category.
func GetCategory(ctx context.Context, db *sql.DB, id uuid.UUID) (Category, error) {
	org, err := orgctx.From(ctx)
	if err != nil {
		return Category{}, err
	}
	c := Category{ID: id}
	err = db.QueryRowContext(ctx, `SELECT name, schedule_c_line FROM categories WHERE id = $1 AND org_id = $2`, id, org).
		Scan(&c.Name, &c.ScheduleCLine)
	if errors.Is(err, sql.ErrNoRows) {
		return Category{}, apperr.ErrNotFound
	}
	if err != nil {
		return Category{}, fmt.Errorf("get category: %w", err)
	}
	return c, nil
}

// CreateCategory adds a category with a name not yet in use.
func CreateCategory(ctx context.Context, db *sql.DB, in CategoryInput) (uuid.UUID, error) {
	org, err := orgctx.From(ctx)
	if err != nil {
		return uuid.Nil, err
	}
	var id uuid.UUID
	err = saveCategory(ctx, db, uuid.Nil, &in, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx,
			`INSERT INTO categories (org_id, name, schedule_c_line) VALUES ($3, $1, $2) RETURNING id`,
			in.Name, in.ScheduleCLine, org).Scan(&id)
	})
	return id, err
}

// UpdateCategory renames a category or changes its tax line.
func UpdateCategory(ctx context.Context, db *sql.DB, id uuid.UUID, in CategoryInput) error {
	org, err := orgctx.From(ctx)
	if err != nil {
		return err
	}
	return saveCategory(ctx, db, id, &in, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE categories SET name = $2, schedule_c_line = $3 WHERE id = $1 AND org_id = $4`,
			id, in.Name, in.ScheduleCLine, org)
		return affected(res, err)
	})
}

// DeleteCategory removes a category nothing uses.
func DeleteCategory(ctx context.Context, db *sql.DB, id uuid.UUID) error {
	org, err := orgctx.From(ctx)
	if err != nil {
		return err
	}
	res, err := db.ExecContext(ctx, `DELETE FROM categories WHERE id = $1 AND org_id = $2`, id, org)
	var pg *pgconn.PgError
	// 23503 is foreign_key_violation; newer Postgres reports RESTRICT as 23001.
	if errors.As(err, &pg) && (pg.Code == "23503" || pg.Code == "23001") {
		return apperr.Invalid("This category is used by expenses or recurring charges, so it can't be deleted.")
	}
	if err := affected(res, err); err != nil {
		return fmt.Errorf("delete category: %w", err)
	}
	return nil
}

func saveCategory(ctx context.Context, db *sql.DB, id uuid.UUID, in *CategoryInput, write func(*sql.Tx) error) error {
	org, err := orgctx.From(ctx)
	if err != nil {
		return err
	}
	if in.Name, err = text("Name", strings.Join(strings.Fields(in.Name), " "), maxName); err != nil {
		return err
	}
	if in.Name == "" {
		return apperr.Invalid("Enter a name.")
	}
	if in.ScheduleCLine, err = text("Schedule C line", in.ScheduleCLine, maxName); err != nil {
		return err
	}
	return inTx(ctx, db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext('category:' || $2::text || ':' || lower($1)))`, in.Name, org); err != nil {
			return fmt.Errorf("lock category: %w", err)
		}
		var taken bool
		err := tx.QueryRowContext(ctx,
			`SELECT EXISTS (SELECT 1 FROM categories WHERE org_id = $3 AND lower(name) = lower($1) AND id <> $2)`,
			in.Name, id, org).Scan(&taken)
		if err != nil {
			return fmt.Errorf("check category: %w", err)
		}
		if taken {
			return apperr.Invalid("There is already a category with that name.")
		}
		return write(tx)
	})
}
