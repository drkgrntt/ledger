// Package auth holds the people, their orgs and roles, passwords and sessions.
package auth

import (
	"database/sql"
	"errors"

	passwords "github.com/drkgrntt/appkit/password"
)

// ErrBadLogin covers both an unknown email and a wrong password.
var ErrBadLogin = passwords.ErrBadLogin

// ErrNoSession means the token belongs to no live session.
var ErrNoSession = errors.New("no session")

// Service is the auth data access.
type Service struct{ db *sql.DB }

func New(db *sql.DB) *Service { return &Service{db} }
