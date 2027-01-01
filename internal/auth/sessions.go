package auth

import (
	"context"
	"database/sql"
	"time"

	"github.com/drkgrntt/appkit/session"
	"github.com/drkgrntt/appkit/session/orgsessions"
	"github.com/google/uuid"
)

const (
	// SessionLifetime runs from the last rotation, so regular use stays signed in.
	SessionLifetime = session.Lifetime
	// SessionRotateAfter is how often the cookie's token is replaced.
	SessionRotateAfter = session.RotateAfter
	// SessionOverlap is how long the previous token still works after a
	// rotation, so requests already in flight don't sign the person out.
	SessionOverlap = session.Overlap
)

// Session is one signed-in browser, working in one org.
type Session = orgsessions.Session

var sessions = orgsessions.New(ErrNotMember)

// CreateSession signs the user in to an org and returns the token for their
// cookie. The user must belong to the org.
func (s *Service) CreateSession(ctx context.Context, userID, orgID uuid.UUID, now time.Time) (string, error) {
	return sessions.Create(ctx, s.db, userID, orgID, now)
}

// FindSession accepts the current token or, briefly after a rotation, the
// previous one.
func (s *Service) FindSession(ctx context.Context, token string, now time.Time) (Session, error) {
	return s.FindSessionWith(ctx, s.db, token, now)
}

// FindSessionWith is FindSession using q, which may be a transaction.
func (s *Service) FindSessionWith(ctx context.Context, q session.Querier, token string, now time.Time) (Session, error) {
	return sessions.Find(ctx, q, token, now)
}

// RotateSession swaps in a new token and extends the session. rotated is false,
// with no error, if another request got there first.
func (s *Service) RotateSession(ctx context.Context, v Session, now time.Time) (token string, rotated bool, err error) {
	return session.Rotate(ctx, s.db, v.Session, now)
}

// DeleteSession signs out the browser holding this token.
func (s *Service) DeleteSession(ctx context.Context, token string) error {
	return session.Delete(ctx, s.db, token)
}

// PruneSessions removes expired sessions, one org at a time.
func (s *Service) PruneSessions(ctx context.Context, now time.Time) (int64, error) {
	return sessions.Prune(ctx, s.db, now)
}

// EndSessions signs an account out everywhere, inside tx.
func (s *Service) EndSessions(ctx context.Context, tx *sql.Tx, userID uuid.UUID) error {
	return sessions.EndAll(ctx, tx, userID)
}
