// Package auth holds the one account, its passwords and its sessions.
package auth

import (
	"database/sql"
	"errors"
)

// ErrBadLogin covers both an unknown email and a wrong password.
var ErrBadLogin = errors.New("wrong email or password")

// ErrNoSession means the token belongs to no live session.
var ErrNoSession = errors.New("no session")

// Service is the auth data access.
type Service struct{ db *sql.DB }

func New(db *sql.DB) *Service { return &Service{db} }
