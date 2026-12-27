// Command createuser makes an account in an org, adds an existing account to
// another org, removes one from an org, or resets one account's password. It
// never overwrites an existing account unless -reset is given, and never
// deletes an account.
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
	"time"

	"github.com/google/uuid"
	_ "github.com/joho/godotenv/autoload"
	"golang.org/x/term"

	"ledger/internal/auth"
	"ledger/internal/database"
)

type options struct {
	email, org, role string
	reset, join      bool
	remove           bool
}

func main() {
	var o options
	flag.StringVar(&o.email, "email", "", "login email (required)")
	flag.StringVar(&o.org, "org", "", "org id, from createorg (required to create or join)")
	flag.StringVar(&o.role, "role", "", "owner or member (default member); not with -remove")
	flag.BoolVar(&o.reset, "reset", false, "change this existing account's password; no org needed")
	flag.BoolVar(&o.join, "join", false, "add this existing account to -org; no password asked")
	flag.BoolVar(&o.remove, "remove", false, "take this account out of -org: revokes the API tokens it made there and stops its running timer; the account stays; no password asked")
	flag.Parse()
	if err := run(o); err != nil {
		fmt.Fprintln(os.Stderr, "createuser:", err)
		os.Exit(1)
	}
}

// validate checks the flags before anything is asked or opened.
func validate(o options) error {
	if o.email == "" {
		return errors.New("-email is required")
	}
	if o.reset && o.join {
		return errors.New("use -reset or -join, not both")
	}
	if o.remove && (o.reset || o.join || o.role != "") {
		return errors.New("-remove cannot be combined with -reset, -join or -role")
	}
	if !o.reset {
		if _, err := uuid.Parse(o.org); err != nil {
			return errors.New("-org must be an org id (run createorg first)")
		}
	}
	return nil
}

// needsPassword is true for the two actions that set one.
func needsPassword(o options) bool { return !o.join && !o.remove }

func run(o options) error {
	if err := validate(o); err != nil {
		return err
	}
	ctx := context.Background()
	password := ""
	if needsPassword(o) {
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
	return execute(ctx, auth.New(db), o, password, time.Now(), os.Stdout)
}

// execute does what the flags ask and says what happened on out. o has passed
// validate.
func execute(ctx context.Context, svc *auth.Service, o options, password string, now time.Time, out io.Writer) error {
	role := o.role
	if role == "" {
		role = auth.RoleMember
	}
	var org uuid.UUID
	if !o.reset {
		org, _ = uuid.Parse(o.org)
	}
	switch {
	case o.reset:
		if err := svc.SetPassword(ctx, o.email, password); err != nil {
			return err
		}
		fmt.Fprintln(out, "Password changed. That account was signed out everywhere.")
	case o.remove:
		id, err := svc.UserByEmail(ctx, o.email)
		if err != nil {
			return err
		}
		// The same removal the members screen runs, so tokens, sessions and the
		// timer behave the same.
		res, err := svc.RemoveMemberByOperator(ctx, org, id, now)
		switch {
		case errors.Is(err, auth.ErrNotMember):
			return err
		case errors.Is(err, auth.ErrLastOwner):
			return fmt.Errorf("%w; add or promote another owner first", err)
		case err != nil:
			return err
		}
		fmt.Fprintln(out, "Removed from the org.")
		fmt.Fprintf(out, "%d API %s revoked (tokens with no recorded maker are not touched; check the tokens page).\n",
			res.TokensRevoked, plural(res.TokensRevoked, "token", "tokens"))
		if res.TimerStopped {
			fmt.Fprintln(out, "Its running timer in this org was stopped.")
		}
		if res.OtherOrgs == 0 {
			fmt.Fprintln(out, "The account still exists but is in no org, so it cannot sign in. Add it to an org with -join to restore access.")
		} else {
			fmt.Fprintf(out, "The account is still in %d other %s; its sessions moved there.\n", res.OtherOrgs, plural(res.OtherOrgs, "org", "orgs"))
		}
	case o.join:
		id, err := svc.UserByEmail(ctx, o.email)
		if err != nil {
			return err
		}
		if err := svc.AddMember(ctx, id, org, role); err != nil {
			return err
		}
		fmt.Fprintln(out, "Added to the org as", role+".")
	default:
		_, err := svc.CreateUserInOrg(ctx, o.email, password, org, role)
		if errors.Is(err, auth.ErrUserExists) {
			return errors.New("that email already has an account; use -join to add it to an org or -reset to change its password")
		}
		if err != nil {
			return err
		}
		fmt.Fprintln(out, "Account created in the org as", role+".")
	}
	return nil
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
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
