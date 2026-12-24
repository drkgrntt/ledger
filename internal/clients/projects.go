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

// Project is a piece of work for one client.
type Project struct {
	ID         uuid.UUID
	ClientID   uuid.UUID
	ClientName string
	Name       string
	RateCents  *int64 // nil: use the client's default rate
	ArchivedAt *time.Time
}

// ProjectInput is what the user can set on a project. ClientID is only read on
// create: moving a project would strand its time entries.
type ProjectInput struct {
	ClientID  uuid.UUID
	Name      string
	RateCents *int64
}

// Joins name the org from both sides: the SQL lint counts one filter per table.
const projectSelect = `
	SELECT p.id, p.client_id, c.name, p.name, p.rate_cents, p.archived_at
	FROM projects p JOIN clients c ON c.id = p.client_id AND c.org_id = p.org_id AND p.org_id = c.org_id `

func scanProject(row interface{ Scan(...any) error }) (Project, error) {
	var p Project
	err := row.Scan(&p.ID, &p.ClientID, &p.ClientName, &p.Name, &p.RateCents, &p.ArchivedAt)
	return p, err
}

// GetProject returns one project, archived or not.
func GetProject(ctx context.Context, db *sql.DB, id uuid.UUID) (Project, error) {
	org, err := orgctx.From(ctx)
	if err != nil {
		return Project{}, err
	}
	p, err := scanProject(db.QueryRowContext(ctx, projectSelect+`WHERE p.id = $1 AND p.org_id = $2`, id, org))
	if errors.Is(err, sql.ErrNoRows) {
		return Project{}, apperr.ErrNotFound
	}
	if err != nil {
		return Project{}, fmt.Errorf("get project: %w", err)
	}
	return p, nil
}

// ListProjects returns one client's projects by name.
func ListProjects(ctx context.Context, db *sql.DB, clientID uuid.UUID, includeArchived bool) ([]Project, error) {
	org, err := orgctx.From(ctx)
	if err != nil {
		return nil, err
	}
	return queryProjects(ctx, db, projectSelect+`
		WHERE p.org_id = $4 AND p.client_id = $1 AND ($2 OR p.archived_at IS NULL)
		ORDER BY lower(p.name), p.id
		LIMIT $3`, clientID, includeArchived, maxList, org)
}

// PickerProjects returns the projects a form may offer: active ones of active
// clients, plus keep (the one already chosen) if it is not uuid.Nil.
func PickerProjects(ctx context.Context, db *sql.DB, keep uuid.UUID) ([]Project, error) {
	org, err := orgctx.From(ctx)
	if err != nil {
		return nil, err
	}
	return queryProjects(ctx, db, projectSelect+`
		WHERE p.org_id = $3 AND ((p.archived_at IS NULL AND c.archived_at IS NULL) OR p.id = $1)
		ORDER BY (p.id = $1) DESC, lower(c.name), lower(p.name), p.id
		LIMIT $2`, keep, maxList, org)
}

func queryProjects(ctx context.Context, db *sql.DB, query string, args ...any) ([]Project, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list projects: %w", err)
	}
	defer rows.Close()
	var out []Project
	for rows.Next() {
		p, err := scanProject(rows)
		if err != nil {
			return nil, fmt.Errorf("list projects: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (in ProjectInput) clean() (ProjectInput, error) {
	var err error
	if in.Name, err = text("Project name", in.Name, 200); err != nil {
		return in, err
	}
	if in.Name == "" {
		return in, apperr.Invalid("Project name is required.")
	}
	if in.RateCents != nil {
		return in, checkRate(*in.RateCents)
	}
	return in, nil
}

// CreateProject adds a project to an active client.
func CreateProject(ctx context.Context, db *sql.DB, in ProjectInput) (uuid.UUID, error) {
	in, err := in.clean()
	if err != nil {
		return uuid.Nil, err
	}
	org, err := orgctx.From(ctx)
	if err != nil {
		return uuid.Nil, err
	}
	var id uuid.UUID
	err = db.QueryRowContext(ctx, `
		INSERT INTO projects (org_id, client_id, name, rate_cents)
		SELECT org_id, id, $2, $3 FROM clients WHERE id = $1 AND org_id = $4 AND archived_at IS NULL
		RETURNING id`, in.ClientID, in.Name, in.RateCents, org).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		if _, err := Get(ctx, db, in.ClientID); err != nil {
			return uuid.Nil, err
		}
		return uuid.Nil, apperr.Invalid("This client is archived. Unarchive it to add projects.")
	}
	if err != nil {
		return uuid.Nil, fmt.Errorf("create project: %w", err)
	}
	return id, nil
}

// UpdateProject saves a project's name and rate.
func UpdateProject(ctx context.Context, db *sql.DB, id uuid.UUID, in ProjectInput) error {
	in, err := in.clean()
	if err != nil {
		return err
	}
	org, err := orgctx.From(ctx)
	if err != nil {
		return err
	}
	return execOne(ctx, db, "update project",
		`UPDATE projects SET name = $2, rate_cents = $3 WHERE id = $1 AND org_id = $4`, id, in.Name, in.RateCents, org)
}

// ArchiveProject hides a project from pickers.
func ArchiveProject(ctx context.Context, db *sql.DB, id uuid.UUID) error {
	org, err := orgctx.From(ctx)
	if err != nil {
		return err
	}
	return execOne(ctx, db, "archive project",
		`UPDATE projects SET archived_at = COALESCE(archived_at, now()) WHERE id = $1 AND org_id = $2`, id, org)
}
