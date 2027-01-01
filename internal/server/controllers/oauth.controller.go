package controllers

import (
	"errors"
	"time"

	"github.com/a-h/templ"
	"github.com/drkgrntt/appkit/oauth"
	"github.com/drkgrntt/appkit/session"
	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"

	"ledger/internal/auth"
	"ledger/internal/server/middleware"
	"ledger/internal/views"
)

// signedIn is the user of a request on a public page, or uuid.Nil.
func signedIn(d Deps) func(*fiber.Ctx) (uuid.UUID, error) {
	find := signedInWith(d)
	return func(c *fiber.Ctx) (uuid.UUID, error) { return find(c, d.DB) }
}

// signedInWith looks the session up with q, which may be a transaction.
func signedInWith(d Deps) func(*fiber.Ctx, session.Querier) (uuid.UUID, error) {
	return func(c *fiber.Ctx, q session.Querier) (uuid.UUID, error) {
		s, err := d.Auth.FindSessionWith(c.UserContext(), q, c.Cookies(middleware.CookieName), d.Now())
		if errors.Is(err, auth.ErrNoSession) {
			return uuid.Nil, nil
		}
		return s.UserID, err
	}
}

// mountOAuth adds sign-in for MCP connectors: appkit's oauth package. It is
// mounted from the settings controller, which shows its section.
func mountOAuth(app fiber.Router, d Deps) *oauth.Server {
	return oauth.Mount(app, oauth.Config{
		DB: d.DB, Now: d.Now, BaseURL: d.BaseURL, App: "ledger", Store: d.OAuth,
		Mail: d.Mail, Tasks: d.Tasks, SecureCookies: d.SecureCookies,
		SignedIn: signedInWith(d),
		Logout: func(c *fiber.Ctx) error {
			if err := d.Auth.DeleteSession(c.UserContext(), c.Cookies(middleware.CookieName)); err != nil {
				return err
			}
			middleware.ClearSessionCookie(c, d.SecureCookies)
			return nil
		},
		UserID: middleware.UserID,
		OrgID:  middleware.OrgID,
		Zone: func(c *fiber.Ctx) *time.Location {
			loc, err := d.Settings.Location(c.UserContext())
			if err != nil {
				return time.UTC // only for showing dates
			}
			return loc
		},
		Page: func(c *fiber.Ctx, title string, body templ.Component) error {
			return Render(c, views.SignedOut(title, body))
		},
	})
}
