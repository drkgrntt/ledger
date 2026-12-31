// Package deps is what controllers and jobs are handed.
package deps

import (
	"database/sql"
	"log/slog"
	"net/url"
	"os"
	"strings"
	"time"

	"ledger/internal/auth"
	"ledger/internal/desk"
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
	// AccessFormURL is where the signed-out request-access form posts. "" turns
	// the feature off.
	AccessFormURL string
	// TurnstileSiteKey is the public key of the human check on that form. "" leaves
	// the check off, which the forms service refuses if it requires one.
	TurnstileSiteKey string
	Desk             *desk.Link // nil hides the Feedback link
}

// New wires the standard dependencies with the real clock.
func New(db *sql.DB, secureCookies bool) Deps {
	return Deps{
		DB:               db,
		Auth:             auth.New(db),
		Settings:         settings.New(db),
		Now:              time.Now,
		SecureCookies:    secureCookies,
		Mail:             mail.FromEnv(),
		AccessFormURL:    accessFormURL(os.Getenv("ACCESS_FORM_URL")),
		TurnstileSiteKey: os.Getenv("TURNSTILE_SITE_KEY"),
		Desk:             desk.FromEnv(),
	}
}

// accessFormURL returns raw when it is an absolute https URL. Anything else
// turns the request-access feature off, and a bad value is logged.
func accessFormURL(raw string) string {
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	// A quote, comma or semicolon in the host would add a directive to the CSP.
	if err != nil || u.Scheme != "https" || u.Host == "" || strings.ContainsAny(u.Host, "'\";,") {
		slog.Warn("request access is off: ACCESS_FORM_URL must be an absolute https URL")
		return ""
	}
	return raw
}
