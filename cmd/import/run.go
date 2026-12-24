package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"

	"ledger/internal/auth"
	"ledger/internal/database"
	"ledger/internal/importer/freshbooks"
	"ledger/internal/orgctx"
	"ledger/internal/settings"
)

// guard refuses an --apply against production unless it was confirmed.
func guard(apply bool, appEnv string, confirmed bool) error {
	if apply && appEnv == "production" && !confirmed {
		return errors.New("APP_ENV=production: --apply needs --i-know-this-is-production as well")
	}
	return nil
}

// openDB connects with the usual DB_* variables and says where, never with the
// password.
func openDB(ctx context.Context, out io.Writer, mode string) (*sql.DB, error) {
	cfg := database.ConfigFromEnv()
	fmt.Fprintf(out, "%s against database %q on host %q\n", mode, cfg.Database, cfg.Host)
	return database.Open(ctx, cfg.DSN())
}

// orgFlag registers -org, required: an import always goes into one org.
func orgFlag(flags *flag.FlagSet) *string {
	return flags.String("org", "", "id of the org to import into (required; createorg prints it)")
}

// inOrg checks the org exists and returns ctx working inside it. Time entries
// need a person, so they go to the org's oldest owner.
func inOrg(ctx context.Context, db *sql.DB, id string) (context.Context, error) {
	org, err := uuid.Parse(id)
	if err != nil {
		return nil, errors.New("-org must be an org id")
	}
	owner, err := auth.New(db).OldestOwner(ctx, org)
	if err != nil {
		return nil, fmt.Errorf("org %s: %w", org, err)
	}
	return orgctx.WithUser(orgctx.With(ctx, org), owner), nil
}

func runImport(ctx context.Context, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("run", flag.ContinueOnError)
	dir := flags.String("dir", rawDir, "where fetch saved the raw records")
	apply := flags.Bool("apply", false, "write to the database (default is a dry run)")
	prod := flags.Bool("i-know-this-is-production", false, "needed with --apply when APP_ENV=production")
	org := orgFlag(flags)
	if err := flags.Parse(args); err != nil {
		return err
	}
	mode := "DRY RUN"
	if *apply {
		mode = "APPLY"
	}
	if err := guard(*apply, os.Getenv("APP_ENV"), *prod); err != nil {
		return err
	}
	raw, err := freshbooks.Load(*dir)
	if err != nil {
		return err
	}
	db, err := openDB(ctx, out, mode)
	if err != nil {
		return err
	}
	defer db.Close()
	ctx, err = inOrg(ctx, db, *org)
	if err != nil {
		return err
	}
	rep, err := freshbooks.Run(ctx, db, raw, *apply)
	if err != nil {
		return fmt.Errorf("%s failed, nothing was written: %w", mode, err)
	}
	rep.Write(out)
	return nil
}

func runReconcile(ctx context.Context, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("reconcile", flag.ContinueOnError)
	dir := flags.String("dir", rawDir, "where fetch saved the raw records")
	org := orgFlag(flags)
	if err := flags.Parse(args); err != nil {
		return err
	}
	raw, err := freshbooks.Load(*dir)
	if err != nil {
		return err
	}
	db, err := openDB(ctx, out, "RECONCILE")
	if err != nil {
		return err
	}
	defer db.Close()
	ctx, err = inOrg(ctx, db, *org)
	if err != nil {
		return err
	}
	rec, err := freshbooks.Reconcile(ctx, db, raw)
	if err != nil {
		return err
	}
	rec.Write(out)
	if n := len(rec.Differences()); n > 0 {
		return fmt.Errorf("%d differences", n)
	}
	return nil
}

func runMileage(ctx context.Context, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("mileage", flag.ContinueOnError)
	dir := flags.String("dir", "tmp/freshbooks-exports", "where the Mileage Tracking Report CSVs are")
	apply := flags.Bool("apply", false, "write to the database (default is a dry run)")
	prod := flags.Bool("i-know-this-is-production", false, "needed with --apply when APP_ENV=production")
	org := orgFlag(flags)
	if err := flags.Parse(args); err != nil {
		return err
	}
	mode := "DRY RUN"
	if *apply {
		mode = "APPLY"
	}
	if err := guard(*apply, os.Getenv("APP_ENV"), *prod); err != nil {
		return err
	}
	files, err := filepath.Glob(filepath.Join(*dir, "mileage_tracking*.csv"))
	if err != nil || len(files) == 0 {
		return fmt.Errorf("no mileage_tracking*.csv files in %s", *dir)
	}
	db, err := openDB(ctx, out, mode)
	if err != nil {
		return err
	}
	defer db.Close()
	ctx, err = inOrg(ctx, db, *org)
	if err != nil {
		return err
	}
	cfg, err := settings.New(db).Get(ctx)
	if err != nil {
		return err
	}
	loc, err := time.LoadLocation(cfg.Timezone)
	if err != nil {
		return fmt.Errorf("business timezone: %w", err)
	}
	var all []freshbooks.MileageTrip
	for _, f := range files {
		fh, err := os.Open(f)
		if err != nil {
			return err
		}
		trips, err := freshbooks.ParseMileage(fh, loc)
		fh.Close()
		if err != nil {
			return fmt.Errorf("%s: %w", filepath.Base(f), err)
		}
		all = append(all, trips...)
	}
	rep, err := freshbooks.RunMileage(ctx, db, all, *apply)
	if err != nil {
		return fmt.Errorf("%s failed, nothing was written: %w", mode, err)
	}
	rep.Write(out)
	return nil
}
