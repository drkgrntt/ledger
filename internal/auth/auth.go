// Package auth holds the people, their orgs and roles, passwords and sessions.
package auth

import (
	"database/sql"

	passwords "github.com/drkgrntt/appkit/password"
	"github.com/drkgrntt/appkit/session"
)

// ErrBadLogin covers both an unknown email and a wrong password.
var ErrBadLogin = passwords.ErrBadLogin

// ErrNoSession means the token belongs to no live session.
var ErrNoSession = session.ErrNoSession

// Service is the auth data access.
type Service struct{ db *sql.DB }

func New(db *sql.DB) *Service { return &Service{db} }
