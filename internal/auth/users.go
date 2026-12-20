package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/mail"
	"strings"

	"github.com/google/uuid"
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

// UpsertUser creates the single account, or replaces it, and ends every
// session.
func (s *Service) UpsertUser(ctx context.Context, email, password string) error {
	email = strings.TrimSpace(email)
	if a, err := mail.ParseAddress(email); err != nil || a.Address != email {
		return apperr.Invalid("Enter a valid email address.")
	}
	if len(password) < minPassword || len(password) > maxPassword {
		return apperr.Invalid(fmt.Sprintf("Password must be %d to %d bytes.", minPassword, maxPassword))
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcryptCost)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// Two runs at once must not leave two accounts.
	if _, err := tx.ExecContext(ctx, `LOCK TABLE users IN EXCLUSIVE MODE`); err != nil {
		return fmt.Errorf("lock users: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sessions`); err != nil {
		return fmt.Errorf("end sessions: %w", err)
	}
	res, err := tx.ExecContext(ctx, `UPDATE users SET email = $1, password_hash = $2`, email, string(hash))
	if err != nil {
		return fmt.Errorf("update user: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO users (email, password_hash) VALUES ($1, $2)`, email, string(hash)); err != nil {
			return fmt.Errorf("create user: %w", err)
		}
	}
	return tx.Commit()
}
