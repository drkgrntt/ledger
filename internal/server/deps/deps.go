// Package deps is what controllers and jobs are handed.
package deps

import (
	"database/sql"
	"time"

	"ledger/internal/auth"
	"ledger/internal/mail"
	"ledger/internal/settings"
)

// Deps is shared by every controller and job. Use Now instead of time.Now so
// tests can control the clock.
type Deps struct {
	DB            *sql.DB
	Auth          *auth.Service
	Settings      *settings.Store
	Now           func() time.Time
	SecureCookies bool
	Mail          mail.Sender // nil when email is not configured
}

// New wires the standard dependencies with the real clock.
func New(db *sql.DB, secureCookies bool) Deps {
	return Deps{
		DB:            db,
		Auth:          auth.New(db),
		Settings:      settings.New(db),
		Now:           time.Now,
		SecureCookies: secureCookies,
		Mail:          mail.FromEnv(),
	}
}
