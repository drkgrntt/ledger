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
	OrgID     uuid.UUID // the org the session is working in now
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

// CreateSession signs the user in to an org and returns the token for their
// cookie. The user must belong to the org.
func (s *Service) CreateSession(ctx context.Context, userID, orgID uuid.UUID, now time.Time) (string, error) {
	token, hash, err := newToken()
	if err != nil {
		return "", err
	}
	if _, err := s.RoleIn(ctx, userID, orgID); err != nil {
		return "", err
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO sessions (user_id, org_id, token_hash, rotated_at, expires_at)
		VALUES ($1, $2, $3, $4, $5)`, userID, orgID, hash, now, now.Add(SessionLifetime))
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
		SELECT id, user_id, org_id, token_hash, rotated_at FROM sessions
		WHERE expires_at > $2
		  AND (token_hash = $1 OR (previous_token_hash = $1 AND previous_valid_until > $2))
		  AND EXISTS (SELECT 1 FROM memberships m WHERE m.user_id = sessions.user_id AND m.org_id = sessions.org_id)`,
		hashToken(token), now).Scan(&v.ID, &v.UserID, &v.OrgID, &v.TokenHash, &v.RotatedAt)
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

// PruneSessions removes expired sessions, one org at a time.
func (s *Service) PruneSessions(ctx context.Context, now time.Time) (int64, error) {
	var total int64
	err := s.eachOrg(ctx, func(org uuid.UUID) error {
		res, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE org_id = $1 AND expires_at <= $2`, org, now)
		if err != nil {
			return fmt.Errorf("prune sessions: %w", err)
		}
		n, err := res.RowsAffected()
		total += n
		return err
	})
	return total, err
}

// eachOrg runs fn once per org. Work that spans orgs goes through here, so each
// statement still names one org (tenancy rule 9).
func (s *Service) eachOrg(ctx context.Context, fn func(org uuid.UUID) error) error {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM orgs ORDER BY created_at, id`)
	if err != nil {
		return err
	}
	var orgs []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		orgs = append(orgs, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, org := range orgs {
		if err := fn(org); err != nil {
			return err
		}
	}
	return nil
}
