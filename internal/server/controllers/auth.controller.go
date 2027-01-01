package controllers

import (
	"context"
	"errors"
	"github.com/drkgrntt/appkit/oauth"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"

	"ledger/internal/apperr"
	"ledger/internal/auth"
	"ledger/internal/server/middleware"
	"ledger/internal/views"
)

// maxEmailLen is the longest valid email address.
const maxEmailLen = 254

// budgetKey is the failed-login budget's key for an email. The key is held in
// memory for an hour, so an email too long to be real has none and is refused.
func budgetKey(email string) (string, bool) {
	key := strings.ToLower(strings.TrimSpace(email))
	return key, len(key) <= maxEmailLen
}

func init() {
	Register(func(app fiber.Router, d Deps) {
		app.Get("/health", func(c *fiber.Ctx) error {
			ctx, cancel := context.WithTimeout(c.UserContext(), time.Second)
			defer cancel()
			if err := d.DB.PingContext(ctx); err != nil {
				return c.Status(fiber.StatusServiceUnavailable).SendString("down")
			}
			return c.SendString("up")
		})

		app.Get("/login", func(c *fiber.Ctx) error {
			return Render(c, views.Login("", "", d.AccessFormURL != "", d.Mail != nil))
		})

		// Public, GET only. The form posts to another service, so the app stores
		// nothing. Off unless ACCESS_FORM_URL is set.
		app.Get("/request-access", func(c *fiber.Ctx) error {
			if d.AccessFormURL == "" {
				return fiber.ErrNotFound
			}
			c.Set("Content-Security-Policy", middleware.FormActionCSP(d.AccessFormURL))
			if d.TurnstileSiteKey != "" {
				middleware.AllowTurnstile(c)
			}
			return Render(c, views.RequestAccess(d.AccessFormURL, d.TurnstileSiteKey))
		})

		limit := middleware.RateLimit(10, 5*time.Minute, d.Now)
		// 10 failures an hour per client and account, 100 per account from anywhere.
		failures := middleware.NewBudget(10, 100, time.Hour, d.Now)
		app.Post("/login", limit, func(c *fiber.Ctx) error {
			email := c.FormValue("email")
			key, ok := budgetKey(email)
			if !ok {
				c.Status(fiber.StatusUnprocessableEntity)
				return Render(c, views.Login("", "Wrong email or password.", d.AccessFormURL != "", d.Mail != nil))
			}
			client := middleware.ClientKey(c)
			if !failures.Take(client, key) {
				return fiber.NewError(fiber.StatusTooManyRequests, "Too many failed logins. Try again in an hour.")
			}
			userID, err := d.Auth.Authenticate(c.UserContext(), email, c.FormValue("password"))
			if errors.Is(err, auth.ErrBadLogin) {
				c.Status(fiber.StatusUnprocessableEntity)
				return Render(c, views.Login(email, "Wrong email or password.", d.AccessFormURL != "", d.Mail != nil))
			}
			if err != nil {
				return err
			}
			failures.Refund(client, key)
			// Replace, don't accumulate, this browser's session.
			if err := d.Auth.DeleteSession(c.UserContext(), c.Cookies(middleware.CookieName)); err != nil {
				return err
			}
			// A login starts in the user's oldest org; the menu switches from there.
			orgs, err := d.Auth.OrgsOf(c.UserContext(), userID)
			if err != nil {
				return err
			}
			if len(orgs) == 0 {
				c.Status(fiber.StatusForbidden)
				return Render(c, views.Login(email, "This account is not in any org. Ask the owner to add it.", d.AccessFormURL != "", d.Mail != nil))
			}
			token, err := d.Auth.CreateSession(c.UserContext(), userID, orgs[0].ID, d.Now())
			if err != nil {
				return err
			}
			middleware.SetSessionCookie(c, token, d.SecureCookies)
			// Back to the consent page, for someone who came from an MCP client.
			return c.Redirect(oauth.AfterLogin(c, "/"), fiber.StatusSeeOther)
		})

		// Switching checks membership in the database, so an id the user does not
		// belong to is the same "not found" as one that does not exist.
		app.Post("/org", func(c *fiber.Ctx) error {
			id, err := uuid.Parse(c.FormValue("org_id"))
			if err != nil {
				return apperr.ErrNotFound
			}
			err = d.Auth.SwitchOrg(c.UserContext(), middleware.SessionID(c), middleware.UserID(c), id)
			if errors.Is(err, auth.ErrNotMember) {
				return apperr.ErrNotFound
			}
			if err != nil {
				return err
			}
			return c.Redirect("/", fiber.StatusSeeOther)
		})

		app.Post("/logout", func(c *fiber.Ctx) error {
			if err := d.Auth.DeleteSession(c.UserContext(), c.Cookies(middleware.CookieName)); err != nil {
				return err
			}
			middleware.ClearSessionCookie(c, d.SecureCookies)
			return c.Redirect("/login", fiber.StatusSeeOther)
		})
	})
}
