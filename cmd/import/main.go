// Command import brings FreshBooks data into ledger: authorize, fetch the raw
// records, map them into the database (dry run unless --apply), and reconcile.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"

	_ "github.com/joho/godotenv/autoload"

	"ledger/internal/importer/freshbooks"
)

const usage = `usage (run from the repository root):
  go run ./cmd/import auth              print the link that grants access
  go run ./cmd/import auth -code CODE   finish signing in
  go run ./cmd/import probe             save one page of each resource to tmp/
  go run ./cmd/import fetch             save every record to tmp/freshbooks-raw/ (read-only API calls)
  go run ./cmd/import run               map the saved records into the database: dry run
  go run ./cmd/import run --apply       the same, committed (add --i-know-this-is-production when APP_ENV=production)
  go run ./cmd/import reconcile         compare the saved records with the database; exit 1 on any difference`

const rawDir = "tmp/freshbooks-raw"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("%s", usage)
	}
	switch args[0] {
	case "run":
		return runImport(ctx, args[1:], os.Stdout)
	case "reconcile":
		return runReconcile(ctx, args[1:], os.Stdout)
	case "mileage":
		return runMileage(ctx, args[1:], os.Stdout)
	}
	id, secret, redirect := os.Getenv("FRESHBOOKS_CLIENT_ID"), os.Getenv("FRESHBOOKS_CLIENT_SECRET"), os.Getenv("FRESHBOOKS_REDIRECT_URI")
	if id == "" || secret == "" || redirect == "" {
		return fmt.Errorf("set FRESHBOOKS_CLIENT_ID, FRESHBOOKS_CLIENT_SECRET and FRESHBOOKS_REDIRECT_URI in .env")
	}
	client := freshbooks.New(id, secret, redirect, "tmp/freshbooks-grant.json")

	switch args[0] {
	case "auth":
		flags := flag.NewFlagSet("auth", flag.ContinueOnError)
		code := flags.String("code", "", "code from the redirect address")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if *code == "" {
			fmt.Println("Open this, allow access, then copy the code= value from the address you land on:")
			fmt.Println(client.AuthorizeURL())
			return nil
		}
		if err := client.Exchange(ctx, *code); err != nil {
			return err
		}
		fmt.Println("Signed in. Next: go run ./cmd/import probe")
		return nil
	case "probe":
		return client.Probe(ctx, "tmp/freshbooks-probe", os.Stdout)
	case "fetch":
		flags := flag.NewFlagSet("fetch", flag.ContinueOnError)
		dir := flags.String("dir", rawDir, "where to save the raw records")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		return client.Fetch(ctx, *dir, os.Stdout)
	default:
		return fmt.Errorf("%s", usage)
	}
}
