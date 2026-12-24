package clients

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"ledger/internal/apperr"
	"ledger/internal/importer"
	"ledger/internal/orgctx"
)

// ImportInput is a client from another system. Archived marks a client that was
// deleted or archived there: it must still exist for its invoices to import.
type ImportInput struct {
	Input
	Archived bool
}

// Import creates or updates the client with this source and external id. A
// record that already matches is left alone. Archived only ever sets
// archived_at; an existing date is kept.
func Import(ctx context.Context, db importer.DBTX, in ImportInput, source, externalID string, raw []byte) (uuid.UUID, importer.Outcome, error) {
	clean, err := in.Input.clean()
	if err != nil {
		return uuid.Nil, 0, err
	}
	if source == "" || externalID == "" {
		return uuid.Nil, 0, apperr.Invalid("An imported client needs a source and an id.")
	}
	org, err := orgctx.From(ctx)
	if err != nil {
		return uuid.Nil, 0, err
	}
	id, out, err := importer.Upsert(ctx, db, "clients", source, externalID, `
		INSERT INTO clients (name, contact, email, address, default_rate_cents, archived_at, source, external_id, source_data, org_id)
		VALUES ($1, $2, $3, $4, $5, CASE WHEN $6::boolean THEN now() END, $7, $8, $9::jsonb, $10)
		ON CONFLICT (org_id, source, external_id) DO UPDATE
		SET name = excluded.name, contact = excluded.contact, email = excluded.email,
		    address = excluded.address, default_rate_cents = excluded.default_rate_cents,
		    archived_at = CASE WHEN $6::boolean THEN COALESCE(clients.archived_at, now()) END,
		    source_data = excluded.source_data
		WHERE (clients.name, clients.contact, clients.email, clients.address, clients.default_rate_cents,
		       clients.archived_at IS NOT NULL, clients.source_data)
		      IS DISTINCT FROM (excluded.name, excluded.contact, excluded.email, excluded.address,
		       excluded.default_rate_cents, $6::boolean, excluded.source_data)
		RETURNING id, (xmax = 0)`,
		clean.Name, clean.Contact, clean.Email, clean.Address, clean.DefaultRateCents, in.Archived,
		source, externalID, importer.JSON(raw), org)
	if err != nil {
		return uuid.Nil, 0, fmt.Errorf("import client: %w", err)
	}
	return id, out, nil
}

// ImportProjectInput is a project from another system. ClientExternalID names
// its client, which must have been imported with the same source.
type ImportProjectInput struct {
	ClientExternalID string
	Name             string
	RateCents        *int64
	Archived         bool
}

// ImportProject creates or updates a project.
func ImportProject(ctx context.Context, db importer.DBTX, in ImportProjectInput, source, externalID string, raw []byte) (uuid.UUID, importer.Outcome, error) {
	clean, err := ProjectInput{Name: in.Name, RateCents: in.RateCents}.clean()
	if err != nil {
		return uuid.Nil, 0, err
	}
	if source == "" || externalID == "" {
		return uuid.Nil, 0, apperr.Invalid("An imported project needs a source and an id.")
	}
	org, err := orgctx.From(ctx)
	if err != nil {
		return uuid.Nil, 0, err
	}
	var clientID uuid.UUID
	err = db.QueryRowContext(ctx, `SELECT id FROM clients WHERE org_id = $3 AND source = $1 AND external_id = $2`,
		source, in.ClientExternalID, org).Scan(&clientID)
	if err != nil {
		return uuid.Nil, 0, fmt.Errorf("project %s: its client %s was not imported: %w", externalID, in.ClientExternalID, err)
	}
	id, out, err := importer.Upsert(ctx, db, "projects", source, externalID, `
		INSERT INTO projects (client_id, name, rate_cents, archived_at, source, external_id, source_data, org_id)
		VALUES ($1, $2, $3, CASE WHEN $4::boolean THEN now() END, $5, $6, $7::jsonb, $8)
		ON CONFLICT (org_id, source, external_id) DO UPDATE
		SET client_id = excluded.client_id, name = excluded.name, rate_cents = excluded.rate_cents,
		    archived_at = CASE WHEN $4::boolean THEN COALESCE(projects.archived_at, now()) END,
		    source_data = excluded.source_data
		WHERE (projects.client_id, projects.name, projects.rate_cents, projects.archived_at IS NOT NULL, projects.source_data)
		      IS DISTINCT FROM (excluded.client_id, excluded.name, excluded.rate_cents, $4::boolean, excluded.source_data)
		RETURNING id, (xmax = 0)`,
		clientID, clean.Name, clean.RateCents, in.Archived, source, externalID, importer.JSON(raw), org)
	if err != nil {
		return uuid.Nil, 0, fmt.Errorf("import project: %w", err)
	}
	return id, out, nil
}
