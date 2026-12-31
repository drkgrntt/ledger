// Package apitokens holds the bearer tokens that let MCP clients in. Only a
// SHA-256 of each token is stored; the tokens are random, so no salt is needed.
package apitokens

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"ledger/internal/apperr"
	"ledger/internal/orgctx"
)

const (
	prefix  = "ledger_"
	maxName = 100
	maxList = 200
	// touchEvery keeps a busy client from writing last_used_at on every call.
	touchEvery = 5 * time.Minute
)

// ErrNoToken means the token is unknown or revoked.
var ErrNoToken = errors.New("no such API token")

// Token is one token's record. The token itself is not kept.
type Token struct {
	ID         uuid.UUID
	OrgID      uuid.UUID // the one org this token works in
	Name       string
	CanWrite   bool
	LastUsedAt *time.Time
	RevokedAt  *time.Time
	CreatedAt  time.Time
	// CreatedByEmail is who made the token, or "" when that is unknown (tokens
	// made before makers were recorded, or whose maker's account is gone).
	CreatedByEmail string
	// CreatedByUserID is the same person's id, uuid.Nil when unknown. Only
	// Authenticate fills it.
	CreatedByUserID uuid.UUID
}

func hash(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

// Create makes a token for the context's org, recording the person in the
// context as its maker, and returns it. This is the only time it can be read.
func Create(ctx context.Context, db *sql.DB, name string, canWrite bool) (string, error) {
	name = strings.TrimSpace(name)
	switch {
	case name == "":
		return "", apperr.Invalid("Enter a name.")
	case !utf8.ValidString(name) || strings.ContainsRune(name, 0):
		return "", apperr.Invalid("Name has characters that can't be saved.")
	case utf8.RuneCountInString(name) > maxName:
		return "", apperr.Invalid("Name is limited to 100 characters.")
	}
	org, err := orgctx.From(ctx)
	if err != nil {
		return "", err
	}
	user, err := orgctx.UserFrom(ctx)
	if err != nil {
		return "", err
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("random token: %w", err)
	}
	secret := prefix + base64.RawURLEncoding.EncodeToString(b)
	_, err = db.ExecContext(ctx,
		`INSERT INTO api_tokens (org_id, name, token_hash, can_write, created_by_user_id) VALUES ($1, $2, $3, $4, $5)`,
		org, name, hash(secret), canWrite, user)
	if err != nil {
		return "", fmt.Errorf("create API token: %w", err)
	}
	return secret, nil
}

// List returns tokens, live ones first, newest first.
func List(ctx context.Context, db *sql.DB) ([]Token, error) {
	org, err := orgctx.From(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `
		SELECT t.id, t.name, t.can_write, t.last_used_at, t.revoked_at, t.created_at, COALESCE(u.email, '')
		FROM api_tokens t LEFT JOIN users u ON u.id = t.created_by_user_id
		WHERE t.org_id = $2
		ORDER BY t.revoked_at IS NOT NULL, t.created_at DESC, t.id LIMIT $1`, maxList, org)
	if err != nil {
		return nil, fmt.Errorf("list API tokens: %w", err)
	}
	defer rows.Close()
	var out []Token
	for rows.Next() {
		var t Token
		if err := rows.Scan(&t.ID, &t.Name, &t.CanWrite, &t.LastUsedAt, &t.RevokedAt, &t.CreatedAt, &t.CreatedByEmail); err != nil {
			return nil, fmt.Errorf("list API tokens: %w", err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// Get returns one token.
func Get(ctx context.Context, db *sql.DB, id uuid.UUID) (Token, error) {
	org, err := orgctx.From(ctx)
	if err != nil {
		return Token{}, err
	}
	t := Token{ID: id, OrgID: org}
	err = db.QueryRowContext(ctx,
		`SELECT name, can_write, last_used_at, revoked_at, created_at FROM api_tokens WHERE id = $1 AND org_id = $2`, id, org).
		Scan(&t.Name, &t.CanWrite, &t.LastUsedAt, &t.RevokedAt, &t.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Token{}, apperr.ErrNotFound
	}
	if err != nil {
		return Token{}, fmt.Errorf("get API token: %w", err)
	}
	return t, nil
}

// Revoke turns a token off for good. Revoking twice keeps the first time.
func Revoke(ctx context.Context, db *sql.DB, id uuid.UUID, now time.Time) error {
	org, err := orgctx.From(ctx)
	if err != nil {
		return err
	}
	res, err := db.ExecContext(ctx,
		`UPDATE api_tokens SET revoked_at = COALESCE(revoked_at, $2) WHERE id = $1 AND org_id = $3`, id, now, org)
	if err != nil {
		return fmt.Errorf("revoke API token: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("revoke API token: %w", err)
	}
	if n == 0 {
		return apperr.ErrNotFound
	}
	return nil
}

// Authenticate returns the live token matching secret, or ErrNoToken. The token
// decides the org, so this is the one lookup that has no org to filter by; the
// result carries it for the caller to put in the context.
func Authenticate(ctx context.Context, db *sql.DB, secret string, now time.Time) (Token, error) {
	var t Token
	if !strings.HasPrefix(secret, prefix) {
		return t, ErrNoToken
	}
	var maker uuid.NullUUID
	err := db.QueryRowContext(ctx, `
		SELECT id, org_id, name, can_write, last_used_at, created_at, created_by_user_id FROM api_tokens
		WHERE token_hash = $1 AND revoked_at IS NULL`, hash(secret)).
		Scan(&t.ID, &t.OrgID, &t.Name, &t.CanWrite, &t.LastUsedAt, &t.CreatedAt, &maker)
	t.CreatedByUserID = maker.UUID
	if errors.Is(err, sql.ErrNoRows) {
		return t, ErrNoToken
	}
	if err != nil {
		return t, fmt.Errorf("find API token: %w", err)
	}
	if t.LastUsedAt == nil || now.Sub(*t.LastUsedAt) >= touchEvery {
		if _, err := db.ExecContext(ctx, `UPDATE api_tokens SET last_used_at = $2 WHERE id = $1 AND org_id = $3`, t.ID, now, t.OrgID); err != nil {
			return t, fmt.Errorf("mark API token used: %w", err)
		}
		t.LastUsedAt = &now
	}
	return t, nil
}
