// Package apitokens holds the bearer tokens that let MCP clients in. The store
// is appkit's orgkeys; this file names the app's token prefix and records.
package apitokens

import (
	"context"
	"database/sql"
	"time"

	"github.com/google/uuid"

	"github.com/drkgrntt/appkit/apikey"
	"github.com/drkgrntt/appkit/apikey/orgkeys"
)

// ErrNoToken means the token is unknown or revoked.
var ErrNoToken = apikey.ErrNoToken

var store = orgkeys.New("ledger_")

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
	// made before makers were recorded, or whose maker's account is gone). Only
	// List and Get fill it.
	CreatedByEmail string
	// CreatedByUserID is the same person's id, uuid.Nil when unknown. Only
	// Authenticate fills it.
	CreatedByUserID uuid.UUID
}

func record(t orgkeys.Token) Token {
	return Token{
		ID: t.ID, OrgID: t.OrgID, Name: t.Name, CanWrite: t.CanWrite,
		LastUsedAt: t.LastUsedAt, RevokedAt: t.RevokedAt, CreatedAt: t.CreatedAt,
		CreatedByEmail: t.CreatedBy, CreatedByUserID: t.CreatorID.UUID,
	}
}

// Create makes a token for the context's org, recording the person in the
// context as its maker, and returns it. This is the only time it can be read.
func Create(ctx context.Context, db *sql.DB, name string, canWrite bool) (string, error) {
	return store.CreateByUser(ctx, db, name, canWrite)
}

// List returns tokens, live ones first, newest first.
func List(ctx context.Context, db *sql.DB) ([]Token, error) {
	found, err := store.List(ctx, db)
	if err != nil {
		return nil, err
	}
	var out []Token
	for _, t := range found {
		out = append(out, record(t))
	}
	return out, nil
}

// Get returns one token.
func Get(ctx context.Context, db *sql.DB, id uuid.UUID) (Token, error) {
	t, err := store.Get(ctx, db, id)
	return record(t), err
}

// Revoke turns a token off for good. Revoking twice keeps the first time.
func Revoke(ctx context.Context, db *sql.DB, id uuid.UUID, now time.Time) error {
	return store.Revoke(ctx, db, id, now)
}

// Authenticate returns the live token matching secret, or ErrNoToken. The token
// decides the org.
func Authenticate(ctx context.Context, db *sql.DB, secret string, now time.Time) (Token, error) {
	t, err := store.Authenticate(ctx, db, secret, now)
	return record(t), err
}
