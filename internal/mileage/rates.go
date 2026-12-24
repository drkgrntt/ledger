package mileage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"ledger/internal/apperr"
	"ledger/internal/dates"
	"ledger/internal/orgctx"
)

const maxRates = 500

// Rate applies from its date until a later one starts. CentsPerMile is a plain
// decimal with up to three places.
type Rate struct {
	ID            uuid.UUID
	EffectiveFrom dates.Date
	CentsPerMile  string
}

// RateInput is what the user enters.
type RateInput struct {
	EffectiveFrom dates.Date
	CentsPerMile  string
}

// RateTotal is the miles driven under one rate.
type RateTotal struct {
	EffectiveFrom dates.Date
	CentsPerMile  string
	Miles         string
	AmountCents   int64
}

// Deduction is the mileage deduction for a date range.
type Deduction struct {
	Rates        []RateTotal
	TotalCents   int64
	UnratedMiles string // driven before any rate applies, so not in TotalCents
	HasUnrated   bool
}

// Deduct applies to each trip the latest rate effective on its day. Miles are
// summed per rate and each product is rounded half up once. All the arithmetic
// is Postgres numeric.
func Deduct(ctx context.Context, db *sql.DB, from, to dates.Date) (Deduction, error) {
	d := Deduction{UnratedMiles: "0.00"}
	if !validDate(from) || !validDate(to) || to.Before(from) {
		return d, apperr.Invalid("Choose a start date and a later end date.")
	}
	org, err := orgctx.From(ctx)
	if err != nil {
		return d, err
	}
	rows, err := db.QueryContext(ctx, `
		SELECT r.effective_from, r.cents_per_mile::text, sum(t.miles)::numeric(20, 2)::text,
		       round(sum(t.miles) * r.cents_per_mile)::bigint
		FROM trips t
		LEFT JOIN LATERAL (
			SELECT effective_from, cents_per_mile FROM mileage_rates
			WHERE org_id = $4 AND effective_from <= t.driven_on
			ORDER BY effective_from DESC LIMIT 1
		) r ON true
		WHERE t.org_id = $4 AND t.driven_on BETWEEN $1 AND $2
		GROUP BY r.effective_from, r.cents_per_mile
		ORDER BY r.effective_from
		LIMIT $3`, from, to, maxRates+1, org)
	if err != nil {
		return d, fmt.Errorf("mileage deduction: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			since  dates.Date
			rate   sql.NullString
			miles  string
			amount sql.NullInt64
		)
		if err := rows.Scan(&since, &rate, &miles, &amount); err != nil {
			return d, fmt.Errorf("mileage deduction: %w", err)
		}
		if !rate.Valid {
			d.UnratedMiles, d.HasUnrated = miles, true
			continue
		}
		d.Rates = append(d.Rates, RateTotal{since, rate.String, miles, amount.Int64})
		d.TotalCents += amount.Int64
	}
	return d, rows.Err()
}

// Rates returns rates, newest first.
func Rates(ctx context.Context, db *sql.DB) ([]Rate, error) {
	org, err := orgctx.From(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `
		SELECT id, effective_from, cents_per_mile::text FROM mileage_rates WHERE org_id = $2
		ORDER BY effective_from DESC LIMIT $1`, maxRates, org)
	if err != nil {
		return nil, fmt.Errorf("list mileage rates: %w", err)
	}
	defer rows.Close()
	var out []Rate
	for rows.Next() {
		var r Rate
		if err := rows.Scan(&r.ID, &r.EffectiveFrom, &r.CentsPerMile); err != nil {
			return nil, fmt.Errorf("list mileage rates: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetRate returns one rate.
func GetRate(ctx context.Context, db *sql.DB, id uuid.UUID) (Rate, error) {
	org, err := orgctx.From(ctx)
	if err != nil {
		return Rate{}, err
	}
	r := Rate{ID: id}
	err = db.QueryRowContext(ctx,
		`SELECT effective_from, cents_per_mile::text FROM mileage_rates WHERE id = $1 AND org_id = $2`, id, org).
		Scan(&r.EffectiveFrom, &r.CentsPerMile)
	if errors.Is(err, sql.ErrNoRows) {
		return Rate{}, apperr.ErrNotFound
	}
	if err != nil {
		return Rate{}, fmt.Errorf("get mileage rate: %w", err)
	}
	return r, nil
}

// CreateRate adds a rate.
func CreateRate(ctx context.Context, db *sql.DB, in RateInput) (uuid.UUID, error) {
	var id uuid.UUID
	if err := checkRate(&in); err != nil {
		return id, err
	}
	org, err := orgctx.From(ctx)
	if err != nil {
		return id, err
	}
	err = db.QueryRowContext(ctx,
		`INSERT INTO mileage_rates (org_id, effective_from, cents_per_mile) VALUES ($3, $1, $2) RETURNING id`,
		in.EffectiveFrom, in.CentsPerMile, org).Scan(&id)
	if err != nil {
		return id, rateError("create mileage rate", err)
	}
	return id, nil
}

// UpdateRate corrects a rate.
func UpdateRate(ctx context.Context, db *sql.DB, id uuid.UUID, in RateInput) error {
	if err := checkRate(&in); err != nil {
		return err
	}
	org, err := orgctx.From(ctx)
	if err != nil {
		return err
	}
	res, err := db.ExecContext(ctx,
		`UPDATE mileage_rates SET effective_from = $2, cents_per_mile = $3 WHERE id = $1 AND org_id = $4`,
		id, in.EffectiveFrom, in.CentsPerMile, org)
	if err := affected(res, err); err != nil {
		return rateError("update mileage rate", err)
	}
	return nil
}

// DeleteRate removes a rate.
func DeleteRate(ctx context.Context, db *sql.DB, id uuid.UUID) error {
	org, err := orgctx.From(ctx)
	if err != nil {
		return err
	}
	res, err := db.ExecContext(ctx, `DELETE FROM mileage_rates WHERE id = $1 AND org_id = $2`, id, org)
	if err := affected(res, err); err != nil {
		return fmt.Errorf("delete mileage rate: %w", err)
	}
	return nil
}

var rateRe = regexp.MustCompile(`^(\d{1,4}(\.\d{1,3})?|\.\d{1,3})$`)

func checkRate(in *RateInput) error {
	if !validDate(in.EffectiveFrom) {
		return apperr.Invalid("Enter the date the rate starts.")
	}
	in.CentsPerMile = strings.TrimSpace(in.CentsPerMile)
	if !rateRe.MatchString(in.CentsPerMile) || !nonZero.MatchString(in.CentsPerMile) {
		return apperr.Invalid("Enter cents per mile: more than zero, under 10,000, up to 3 decimals.")
	}
	return nil
}

func rateError(what string, err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return apperr.Invalid("There is already a rate starting on that date.")
	}
	return fmt.Errorf("%s: %w", what, err)
}
