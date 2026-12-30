package middleware

import (
	"errors"
	"log/slog"
	"strings"
	"time"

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
	return path == "/login" || path == "/health" || path == "/request-access" || path == MCPPath || strings.HasPrefix(path, "/static/")
}

// RequireAuth loads the session, rotating it about once a day.
func RequireAuth(d deps.Deps) fiber.Handler {
	return func(c *fiber.Ctx) error {
		if public(c.Path()) {
			return c.Next()
		}
		token, now := c.Cookies(CookieName), d.Now()
		session, err := d.Auth.FindSession(c.UserContext(), token, now)
		if errors.Is(err, auth.ErrNoSession) {
			return signedOut(c)
		}
		if err != nil {
			return err
		}
		if session.NeedsRotation(token, now) {
			fresh, rotated, err := d.Auth.RotateSession(c.UserContext(), session, now)
			if err != nil {
				slog.Error("rotate session", "error", err) // the current token still works
			} else if rotated {
				SetSessionCookie(c, fresh, d.SecureCookies)
			}
		}
		orgs, err := d.Auth.OrgsOf(c.UserContext(), session.UserID)
		if err != nil {
			return err
		}
		choices := make([]orgctx.Choice, len(orgs))
		for i, o := range orgs {
			choices[i] = orgctx.Choice{ID: o.ID, Name: o.Name, Role: o.Role, Current: o.ID == session.OrgID}
		}
		// The org comes from the session row, never from the request.
		ctx := orgctx.WithUser(orgctx.WithChoices(orgctx.With(c.UserContext(), session.OrgID), choices), session.UserID)
		c.SetUserContext(ctx)
		c.Locals(localUserID, session.UserID)
		c.Locals(localOrgID, session.OrgID)
		c.Locals(localSession, session.ID)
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

// signedOut redirects page loads. htmx requests and writes get a 401, because a
// followed redirect ends on a 200 login page and looks like success.
func signedOut(c *fiber.Ctx) error {
	htmx := c.Get("HX-Request") == "true"
	if !htmx && (c.Method() == fiber.MethodGet || c.Method() == fiber.MethodHead) {
		return c.Redirect("/login", fiber.StatusSeeOther)
	}
	if htmx {
		c.Set("HX-Redirect", "/login")
	}
	return c.Status(fiber.StatusUnauthorized).SendString("Your session has ended. Log in again.")
}

func sessionCookie(value string, secure bool, expires time.Time, maxAge int) *fiber.Cookie {
	return &fiber.Cookie{
		Name:     CookieName,
		Value:    value,
		Path:     "/",
		HTTPOnly: true,
		SameSite: fiber.CookieSameSiteLaxMode,
		Secure:   secure,
		Expires:  expires,
		MaxAge:   maxAge,
	}
}

// SetSessionCookie sends the token to the browser.
func SetSessionCookie(c *fiber.Ctx, token string, secure bool) {
	c.Cookie(sessionCookie(token, secure, time.Now().Add(auth.SessionLifetime), int(auth.SessionLifetime.Seconds())))
}

// ClearSessionCookie expires the cookie.
func ClearSessionCookie(c *fiber.Ctx, secure bool) {
	c.Cookie(sessionCookie("", secure, time.Unix(0, 0), -1))
}
