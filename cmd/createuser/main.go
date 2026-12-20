// Command createuser makes the one account, or resets it.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	_ "github.com/joho/godotenv/autoload"
	"golang.org/x/term"

	"ledger/internal/auth"
	"ledger/internal/database"
)

func main() {
	email := flag.String("email", "", "login email (required)")
	flag.Parse()
	if err := run(*email); err != nil {
		fmt.Fprintln(os.Stderr, "createuser:", err)
		os.Exit(1)
	}
}

func run(email string) error {
	if email == "" {
		return errors.New("-email is required")
	}
	password, err := readPassword()
	if err != nil {
		return err
	}
	ctx := context.Background()
	db, err := database.Open(ctx, database.ConfigFromEnv().DSN())
	if err != nil {
		return err
	}
	defer db.Close()
	if err := auth.New(db).UpsertUser(ctx, email, password); err != nil {
		return err
	}
	fmt.Println("Account saved. All sessions were signed out.")
	return nil
}

// readPassword prompts without echo on a terminal, else reads a line of stdin.
// There is no flag for it, which would leave it in shell history.
func readPassword() (string, error) {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return firstLine(os.Stdin)
	}
	fmt.Fprint(os.Stderr, "Password: ")
	b, err := term.ReadPassword(fd)
	fmt.Fprintln(os.Stderr)
	return string(b), err
}

func firstLine(r io.Reader) (string, error) {
	line, err := bufio.NewReader(r).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}
