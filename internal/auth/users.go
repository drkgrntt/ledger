package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/mail"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/crypto/bcrypt"

	"ledger/internal/apperr"
)

const (
	minPassword = 8
	maxPassword = 72 // bcrypt ignores anything longer
	bcryptCost  = 12
)

// dummyHash is compared when the email is unknown, so that a login takes as
// long as a wrong password does and doesn't reveal which emails exist.
var dummyHash = func() []byte {
	h, err := bcrypt.GenerateFromPassword([]byte("no account has this password"), bcryptCost)
	if err != nil {
		panic(err)
	}
	return h
}()

// Authenticate returns the user's id, or ErrBadLogin.
func (s *Service) Authenticate(ctx context.Context, email, password string) (uuid.UUID, error) {
	var (
		id    uuid.UUID
		hash  []byte
		found = true
	)
	err := s.db.QueryRowContext(ctx,
		`SELECT id, password_hash FROM users WHERE lower(email) = lower($1)`,
		strings.TrimSpace(email)).Scan(&id, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		found, hash = false, dummyHash
	} else if err != nil {
		return uuid.Nil, fmt.Errorf("find user: %w", err)
	}

	tooLong := len(password) > maxPassword
	if tooLong {
		password = password[:maxPassword]
	}
	match := bcrypt.CompareHashAndPassword(hash, []byte(password)) == nil
	if !found || !match || tooLong {
		return uuid.Nil, ErrBadLogin
	}
	return id, nil
}

// ErrUserExists means CreateUser found the email already in use. It never
// touches the existing account.
var ErrUserExists = errors.New("a user with that email already exists")

// ErrNoUser means SetPassword found no account with that email.
var ErrNoUser = errors.New("no user with that email")

// checkLogin validates an email and password and hashes the password.
func checkLogin(email, password string) (string, []byte, error) {
	email = strings.TrimSpace(email)
	if a, err := mail.ParseAddress(email); err != nil || a.Address != email {
		return "", nil, apperr.Invalid("Enter a valid email address.")
	}
	if len(password) < minPassword || len(password) > maxPassword {
		return "", nil, apperr.Invalid(fmt.Sprintf("Password must be %d to %d bytes.", minPassword, maxPassword))
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcryptCost)
	if err != nil {
		return "", nil, fmt.Errorf("hash password: %w", err)
	}
	return email, hash, nil
}

// CreateUser makes a new account and nothing else. An email that is already
// taken is ErrUserExists and the existing account is left exactly as it was.
func (s *Service) CreateUser(ctx context.Context, email, password string) (uuid.UUID, error) {
	email, hash, err := checkLogin(email, password)
	if err != nil {
		return uuid.Nil, err
	}
	var id uuid.UUID
	err = s.db.QueryRowContext(ctx,
		`INSERT INTO users (email, password_hash) VALUES ($1, $2) RETURNING id`, email, string(hash)).Scan(&id)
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
	email, hash, err := checkLogin(email, password)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var id uuid.UUID
	err = tx.QueryRowContext(ctx,
		`UPDATE users SET password_hash = $2, updated_at = now() WHERE lower(email) = lower($1) RETURNING id`,
		email, string(hash)).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNoUser
	}
	if err != nil {
		return fmt.Errorf("update user: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	// Sessions are per org, so sign the account out of each org in turn.
	return s.eachOrg(ctx, func(org uuid.UUID) error {
		_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE org_id = $1 AND user_id = $2`, org, id)
		return err
	})
}
