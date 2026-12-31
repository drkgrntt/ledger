package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	passwords "github.com/drkgrntt/appkit/password"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"ledger/internal/apperr"
	"ledger/internal/demo"
)

// Authenticate returns the user's id, or ErrBadLogin.
func (s *Service) Authenticate(ctx context.Context, email, password string) (uuid.UUID, error) {
	return passwords.Authenticate(ctx, s.db, email, password)
}

// ErrUserExists means CreateUser found the email already in use. It never
// touches the existing account.
var ErrUserExists = errors.New("a user with that email already exists")

// ErrNoUser means SetPassword found no account with that email.
var ErrNoUser = errors.New("no user with that email")

// CreateUser makes a new account and nothing else. An email that is already
// taken is ErrUserExists and the existing account is left exactly as it was.
func (s *Service) CreateUser(ctx context.Context, email, password string) (uuid.UUID, error) {
	email, hash, err := passwords.HashLogin(email, password)
	if err != nil {
		return uuid.Nil, err
	}
	var id uuid.UUID
	err = s.db.QueryRowContext(ctx,
		`INSERT INTO users (email, password_hash) VALUES ($1, $2) RETURNING id`, email, hash).Scan(&id)
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return uuid.Nil, ErrUserExists
	}
	if err != nil {
		return uuid.Nil, fmt.Errorf("create user: %w", err)
	}
	return id, nil
}

// SetPassword changes one existing account's password and signs that account
// out everywhere. Other accounts, and every org's API tokens, are untouched.
func (s *Service) SetPassword(ctx context.Context, email, password string) error {
	_, err := passwords.Reset(ctx, s.db, email, password, "update user", func(ctx context.Context, tx *sql.Tx, id uuid.UUID) error {
		return endSessions(ctx, tx, id)
	})
	if errors.Is(err, passwords.ErrNoUser) {
		return ErrNoUser
	}
	return err
}

// endSessions signs an account out of every org. Sessions are per org, so it
// goes org by org.
func endSessions(ctx context.Context, tx *sql.Tx, userID uuid.UUID) error {
	rows, err := tx.QueryContext(ctx, `SELECT id FROM orgs`)
	if err != nil {
		return err
	}
	var orgs []uuid.UUID
	for rows.Next() {
		var org uuid.UUID
		if err := rows.Scan(&org); err != nil {
			rows.Close()
			return err
		}
		orgs = append(orgs, org)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, org := range orgs {
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM sessions WHERE org_id = $1 AND user_id = $2`, org, userID); err != nil {
			return err
		}
	}
	return nil
}

// DemoPasswordMessage is why the demo account keeps its password.
const DemoPasswordMessage = "The demo account's password cannot be changed."

// ErrWrongPassword means the current password given to ChangePassword is wrong.
var ErrWrongPassword = passwords.ErrWrongPassword

// ChangePassword is a signed-in user changing their own password. It needs the
// current password, refuses a new one that is the same, and ends all of that
// account's sessions, so the caller signs this browser in again. API tokens
// belong to an org and are left alone.
func (s *Service) ChangePassword(ctx context.Context, userID uuid.UUID, current, next string) error {
	// The demo login is shared. SetPassword, the operator's command, still works.
	if userID == demo.UserID {
		return apperr.Invalid(DemoPasswordMessage)
	}
	return passwords.Change(ctx, s.db, userID, current, next, passwords.CheckEmail, func(ctx context.Context, tx *sql.Tx, userID uuid.UUID) error {
		if err := endSessions(ctx, tx, userID); err != nil {
			return fmt.Errorf("end sessions: %w", err)
		}
		return nil
	})
}

// CreateUserInOrg makes an account and puts it in an org in one step, so a bad
// org or role leaves no half-made account behind.
func (s *Service) CreateUserInOrg(ctx context.Context, email, password string, org uuid.UUID, role string) (uuid.UUID, error) {
	if role != RoleOwner && role != RoleMember {
		return uuid.Nil, apperr.Invalid("A role is owner or member.")
	}
	email, hash, err := passwords.HashLogin(email, password)
	if err != nil {
		return uuid.Nil, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return uuid.Nil, err
	}
	defer tx.Rollback()
	var id uuid.UUID
	err = tx.QueryRowContext(ctx,
		`INSERT INTO users (email, password_hash) VALUES ($1, $2) RETURNING id`, email, hash).Scan(&id)
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return uuid.Nil, ErrUserExists
	}
	if err != nil {
		return uuid.Nil, fmt.Errorf("create user: %w", err)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO memberships (user_id, org_id, role) VALUES ($1, $2, $3)`, id, org, role)
	if errors.As(err, &pg) && pg.Code == "23503" {
		return uuid.Nil, apperr.Invalid("That org does not exist.")
	}
	if err != nil {
		return uuid.Nil, fmt.Errorf("add member: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return uuid.Nil, err
	}
	return id, nil
}

// Email is the address an account signs in with.
func (s *Service) Email(ctx context.Context, userID uuid.UUID) (string, error) {
	var email string
	if err := s.db.QueryRowContext(ctx, `SELECT email FROM users WHERE id = $1`, userID).Scan(&email); err != nil {
		return "", fmt.Errorf("find email: %w", err)
	}
	return email, nil
}
