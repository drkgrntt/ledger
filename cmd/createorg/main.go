// Command createorg makes an empty org and prints its id on stdout. Add people
// with createuser -org <id>.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"

	_ "github.com/joho/godotenv/autoload"

	"ledger/internal/auth"
	"ledger/internal/database"
)

func main() {
	name := flag.String("name", "", "org name (required)")
	flag.Parse()
	if err := run(*name); err != nil {
		fmt.Fprintln(os.Stderr, "createorg:", err)
		os.Exit(1)
	}
}

func run(name string) error {
	if name == "" {
		return errors.New("-name is required")
	}
	ctx := context.Background()
	db, err := database.Open(ctx, database.ConfigFromEnv().DSN())
	if err != nil {
		return err
	}
	defer db.Close()
	id, err := auth.New(db).CreateOrg(ctx, name)
	if err != nil {
		return err
	}
	fmt.Println(id)
	return nil
}
