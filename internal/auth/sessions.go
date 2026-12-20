package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

const (
	// SessionLifetime runs from the last rotation, so regular use stays signed in.
	SessionLifetime = 30 * 24 * time.Hour
	// SessionRotateAfter is how often the cookie's token is replaced.
	SessionRotateAfter = 24 * time.Hour
	// SessionOverlap is how long the previous token still works after a
	// rotation, so requests already in flight don't sign the person out.
	SessionOverlap = 5 * time.Minute
)

// Session is one signed-in browser. Only the hash of its token is stored.
type Session struct {
	ID        uuid.UUID
	UserID    uuid.UUID
	TokenHash string
	RotatedAt time.Time
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func newToken() (token, hash string, err error) {
	b := make([]byte, 32)
	if _, err = rand.Read(b); err != nil {
		return "", "", err
	}
	token = base64.RawURLEncoding.EncodeToString(b)
	return token, hashToken(token), nil
}

// CreateSession signs the user in and returns the token for their cookie.
func (s *Service) CreateSession(ctx context.Context, userID uuid.UUID, now time.Time) (string, error) {
	token, hash, err := newToken()
	if err != nil {
		return "", err
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO sessions (user_id, token_hash, rotated_at, expires_at)
		VALUES ($1, $2, $3, $4)`, userID, hash, now, now.Add(SessionLifetime))
	if err != nil {
		return "", fmt.Errorf("create session: %w", err)
	}
	return token, nil
}

// FindSession accepts the current token or, briefly after a rotation, the
// previous one.
func (s *Service) FindSession(ctx context.Context, token string, now time.Time) (Session, error) {
	if token == "" {
		return Session{}, ErrNoSession
	}
	var v Session
	err := s.db.QueryRowContext(ctx, `
		SELECT id, user_id, token_hash, rotated_at FROM sessions
		WHERE expires_at > $2
		  AND (token_hash = $1 OR (previous_token_hash = $1 AND previous_valid_until > $2))`,
		hashToken(token), now).Scan(&v.ID, &v.UserID, &v.TokenHash, &v.RotatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, ErrNoSession
	}
	if err != nil {
		return Session{}, fmt.Errorf("find session: %w", err)
	}
	return v, nil
}

// NeedsRotation is true only for the current token; the previous one is just
// riding out its overlap.
func (v Session) NeedsRotation(token string, now time.Time) bool {
	return v.TokenHash == hashToken(token) && now.Sub(v.RotatedAt) >= SessionRotateAfter
}

// RotateSession swaps in a new token and extends the session. rotated is false,
// with no error, if another request got there first.
func (s *Service) RotateSession(ctx context.Context, v Session, now time.Time) (token string, rotated bool, err error) {
	token, hash, err := newToken()
	if err != nil {
		return "", false, err
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE sessions
		SET token_hash = $3, previous_token_hash = token_hash, previous_valid_until = $4,
		    rotated_at = $5, expires_at = $6
		WHERE id = $1 AND token_hash = $2`,
		v.ID, v.TokenHash, hash, now.Add(SessionOverlap), now, now.Add(SessionLifetime))
	if err != nil {
		return "", false, fmt.Errorf("rotate session: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return "", false, err
	}
	return token, true, nil
}

// DeleteSession signs out the browser holding this token.
func (s *Service) DeleteSession(ctx context.Context, token string) error {
	if token == "" {
		return nil
	}
	_, err := s.db.ExecContext(ctx,
		`DELETE FROM sessions WHERE token_hash = $1 OR previous_token_hash = $1`, hashToken(token))
	return err
}

// PruneSessions removes expired sessions.
func (s *Service) PruneSessions(ctx context.Context, now time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at <= $1`, now)
	if err != nil {
		return 0, fmt.Errorf("prune sessions: %w", err)
	}
	return res.RowsAffected()
}
