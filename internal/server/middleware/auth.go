package middleware

import (
	"errors"
	"log/slog"
	"strings"

	"github.com/drkgrntt/appkit/account"
	"github.com/drkgrntt/appkit/invite"
	"github.com/drkgrntt/appkit/mcpauth"
	"github.com/drkgrntt/appkit/oauth"
	"github.com/drkgrntt/appkit/session"
	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"

	"ledger/internal/auth"
	"ledger/internal/orgctx"
	"ledger/internal/server/deps"
)

// CookieName holds the session token.
const CookieName = "ledger_session"

const (
	localUserID  = "userID"
	localOrgID   = "orgID"
	localSession = "sessionID"
)

// public is every path reachable without a session. RequireAuth runs for all
// routes, so a new route is protected unless it is added here. /request-access
// is GET-only and shows a form that posts to another service.
func public(path string) bool {
	// Forgot password, the two emailed links and an invite are used signed out.
	return account.Public(path) || invite.Public(path) || oauth.Public(path) || path == "/login" || path == "/health" || path == "/request-access" || mcpauth.IsPath(path) || strings.HasPrefix(path, "/static/")
}

// RequireAuth loads the session, rotating it about once a day.
func RequireAuth(d deps.Deps) fiber.Handler {
	return func(c *fiber.Ctx) error {
		if public(c.Path()) {
			return c.Next()
		}
		token, now := c.Cookies(CookieName), d.Now()
		sess, err := d.Auth.FindSession(c.UserContext(), token, now)
		if errors.Is(err, auth.ErrNoSession) {
			return session.SignedOut(c)
		}
		if err != nil {
			return err
		}
		if sess.NeedsRotation(token, now) {
			fresh, rotated, err := d.Auth.RotateSession(c.UserContext(), sess, now)
			if err != nil {
				slog.Error("rotate session", "error", err) // the current token still works
			} else if rotated {
				SetSessionCookie(c, fresh, d.SecureCookies)
			}
		}
		orgs, err := d.Auth.OrgsOf(c.UserContext(), sess.UserID)
		if err != nil {
			return err
		}
		choices := make([]orgctx.Choice, len(orgs))
		for i, o := range orgs {
			choices[i] = orgctx.Choice{ID: o.ID, Name: o.Name, Role: o.Role, Current: o.ID == sess.OrgID}
		}
		// The org comes from the session row, never from the request.
		ctx := orgctx.WithUser(orgctx.WithChoices(orgctx.With(c.UserContext(), sess.OrgID), choices), sess.UserID)
		c.SetUserContext(ctx)
		c.Locals(localUserID, sess.UserID)
		c.Locals(localOrgID, sess.OrgID)
		c.Locals(localSession, sess.ID)
		return c.Next()
	}
}

// UserID is the signed-in user.
func UserID(c *fiber.Ctx) uuid.UUID {
	id, _ := c.Locals(localUserID).(uuid.UUID)
	return id
}

// RequireOwner refuses anyone who is not an owner of the org they are working
// in. It reads the role from the database on each request, not from a cookie
// or the context, so a demoted owner loses access at once.
func RequireOwner(d deps.Deps) fiber.Handler {
	return func(c *fiber.Ctx) error {
		role, err := d.Auth.RoleIn(c.UserContext(), UserID(c), OrgID(c))
		if errors.Is(err, auth.ErrNotMember) || (err == nil && role != auth.RoleOwner) {
			return fiber.NewError(fiber.StatusForbidden, "Only an owner of this org can do that.")
		}
		if err != nil {
			return err
		}
		return c.Next()
	}
}

// OrgID is the org the signed-in user is working in.
func OrgID(c *fiber.Ctx) uuid.UUID {
	id, _ := c.Locals(localOrgID).(uuid.UUID)
	return id
}

// SessionID is the signed-in session's row.
func SessionID(c *fiber.Ctx) uuid.UUID {
	id, _ := c.Locals(localSession).(uuid.UUID)
	return id
}

// SetSessionCookie sends the token to the browser.
func SetSessionCookie(c *fiber.Ctx, token string, secure bool) {
	session.SetCookie(c, CookieName, token, secure)
}

// ClearSessionCookie expires the cookie.
func ClearSessionCookie(c *fiber.Ctx, secure bool) {
	session.ClearCookie(c, CookieName, secure)
}
