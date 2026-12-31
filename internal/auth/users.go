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
	"ledger/internal/demo"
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
	// In the same transaction as the new password: both happen or neither does.
	if err := endSessions(ctx, tx, id, ""); err != nil {
		return err
	}
	return tx.Commit()
}

// endSessions signs an account out of every org, apart from the session holding
// the token that hashes to keep. Sessions are per org, so it goes org by org.
func endSessions(ctx context.Context, tx *sql.Tx, userID uuid.UUID, keep string) error {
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
		if _, err := tx.ExecContext(ctx, `
			DELETE FROM sessions
			WHERE org_id = $1 AND user_id = $2 AND token_hash <> $3 AND previous_token_hash IS DISTINCT FROM $3`,
			org, userID, keep); err != nil {
			return err
		}
	}
	return nil
}

// DemoPasswordMessage is why the demo account keeps its password.
const DemoPasswordMessage = "The demo account's password cannot be changed."

// ErrWrongPassword means the current password given to ChangePassword is wrong.
var ErrWrongPassword = errors.New("the current password is wrong")

// ChangePassword is a signed-in user changing their own password. It needs the
// current password, refuses a new one that is the same, and ends that account's
// other sessions; the session holding keepToken stays. API tokens belong to an
// org and are left alone.
func (s *Service) ChangePassword(ctx context.Context, userID uuid.UUID, keepToken, current, next string) error {
	// The demo login is shared. SetPassword, the operator's command, still works.
	if userID == demo.UserID {
		return apperr.Invalid(DemoPasswordMessage)
	}
	var (
		email string
		hash  []byte
	)
	err := s.db.QueryRowContext(ctx, `SELECT email, password_hash FROM users WHERE id = $1`, userID).Scan(&email, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrWrongPassword
	}
	if err != nil {
		return fmt.Errorf("find user: %w", err)
	}
	if len(current) > maxPassword || bcrypt.CompareHashAndPassword(hash, []byte(current)) != nil {
		return ErrWrongPassword
	}
	if next == current {
		return apperr.Invalid("The new password must be different from the current one.")
	}
	_, newHash, err := checkLogin(email, next)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx,
		`UPDATE users SET password_hash = $2, updated_at = now() WHERE id = $1`, userID, string(newHash)); err != nil {
		return fmt.Errorf("change password: %w", err)
	}
	if err := endSessions(ctx, tx, userID, hashToken(keepToken)); err != nil {
		return fmt.Errorf("end other sessions: %w", err)
	}
	return tx.Commit()
}

// CreateUserInOrg makes an account and puts it in an org in one step, so a bad
// org or role leaves no half-made account behind.
func (s *Service) CreateUserInOrg(ctx context.Context, email, password string, org uuid.UUID, role string) (uuid.UUID, error) {
	if role != RoleOwner && role != RoleMember {
		return uuid.Nil, apperr.Invalid("A role is owner or member.")
	}
	email, hash, err := checkLogin(email, password)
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
		`INSERT INTO users (email, password_hash) VALUES ($1, $2) RETURNING id`, email, string(hash)).Scan(&id)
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
