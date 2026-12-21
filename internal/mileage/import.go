package mileage

import (
	"context"
	"fmt"

	"ledger/internal/apperr"
	"ledger/internal/importer"
)

// Import stores one trip from an outside source. A trip already imported under
// the same source and external id is left alone, so a re-run changes nothing.
// Trips are never linked to a client here.
func Import(ctx context.Context, db importer.DBTX, in TripInput, source, externalID string, raw []byte) (created bool, err error) {
	if err := cleanTrip(&in); err != nil {
		return false, err
	}
	if source == "" || externalID == "" {
		return false, apperr.Invalid("An imported trip needs a source and an id.")
	}
	res, err := db.ExecContext(ctx, `
		INSERT INTO trips (driven_on, miles, origin, destination, purpose, source, external_id, source_data)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		ON CONFLICT (source, external_id) DO NOTHING`,
		in.DrivenOn, in.Miles, in.Origin, in.Destination, in.Purpose, source, externalID, importer.JSON(raw))
	if err != nil {
		return false, fmt.Errorf("import trip: %w", err)
	}
	n, err := res.RowsAffected()
	return n == 1, err
}
