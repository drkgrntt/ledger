// Command createuser makes an account in an org, adds an existing account to
// another org, or resets one account's password. It never overwrites an
// existing account unless -reset is given.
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

	"github.com/google/uuid"
	_ "github.com/joho/godotenv/autoload"
	"golang.org/x/term"

	"ledger/internal/auth"
	"ledger/internal/database"
)

type options struct {
	email, org, role string
	reset, join      bool
}

func main() {
	var o options
	flag.StringVar(&o.email, "email", "", "login email (required)")
	flag.StringVar(&o.org, "org", "", "org id, from createorg (required to create or join)")
	flag.StringVar(&o.role, "role", auth.RoleMember, "owner or member")
	flag.BoolVar(&o.reset, "reset", false, "change this existing account's password; no org needed")
	flag.BoolVar(&o.join, "join", false, "add this existing account to -org; no password asked")
	flag.Parse()
	if err := run(o); err != nil {
		fmt.Fprintln(os.Stderr, "createuser:", err)
		os.Exit(1)
	}
}

func run(o options) error {
	if o.email == "" {
		return errors.New("-email is required")
	}
	if o.reset && o.join {
		return errors.New("use -reset or -join, not both")
	}
	var org uuid.UUID
	if !o.reset {
		var err error
		if org, err = uuid.Parse(o.org); err != nil {
			return errors.New("-org must be an org id (run createorg first)")
		}
	}
	ctx := context.Background()
	password := ""
	if !o.join {
		var err error
		if password, err = readPassword(); err != nil {
			return err
		}
	}
	db, err := database.Open(ctx, database.ConfigFromEnv().DSN())
	if err != nil {
		return err
	}
	defer db.Close()
	svc := auth.New(db)

	switch {
	case o.reset:
		if err := svc.SetPassword(ctx, o.email, password); err != nil {
			return err
		}
		fmt.Println("Password changed. That account was signed out everywhere.")
	case o.join:
		id, err := svc.UserByEmail(ctx, o.email)
		if err != nil {
			return err
		}
		if err := svc.AddMember(ctx, id, org, o.role); err != nil {
			return err
		}
		fmt.Println("Added to the org as", o.role+".")
	default:
		id, err := svc.CreateUser(ctx, o.email, password)
		if errors.Is(err, auth.ErrUserExists) {
			return errors.New("that email already has an account; use -join to add it to an org or -reset to change its password")
		}
		if err != nil {
			return err
		}
		if err := svc.AddMember(ctx, id, org, o.role); err != nil {
			return err
		}
		fmt.Println("Account created in the org as", o.role+".")
	}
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
