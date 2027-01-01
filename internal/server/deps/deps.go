// Package deps is what controllers and jobs are handed.
package deps

import (
	"database/sql"
	"github.com/drkgrntt/appkit/account"
	"github.com/drkgrntt/appkit/oauth"
	"github.com/drkgrntt/appkit/usage"
	"github.com/google/uuid"
	"ledger/internal/demo"
	"log/slog"
	"os"
	"time"

	"github.com/drkgrntt/appkit/httpx"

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
	// Tasks sends account email after the response has gone.
	Tasks *account.Tasks
	// OAuth keeps the connections made by signing in from an MCP client.
	OAuth   oauth.Store
	BaseURL string // for links in email
	// Usage counts which pages and MCP tools are used. main closes it.
	Usage *usage.Recorder
}

// connections is sign-in for MCP clients. The demo account and org never
// connect one.
var connections = oauth.New(oauth.Options{
	Name: "ledger", Orgs: true,
	BlockedUsers: []uuid.UUID{demo.UserID},
	BlockedOrgs:  []uuid.UUID{demo.OrgID},
})

// New wires the standard dependencies with the real clock.
func New(db *sql.DB, secureCookies bool) Deps {
	return Deps{
		DB: db, OAuth: connections, Usage: usage.New(db, usage.Options{Orgs: true}),
		Auth:             auth.New(db),
		Settings:         settings.New(db),
		Now:              time.Now,
		Tasks:            account.NewTasks(),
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
	if !httpx.ValidFormURL(raw) {
		slog.Warn("request access is off: ACCESS_FORM_URL must be an absolute https URL")
		return ""
	}
	return raw
}
