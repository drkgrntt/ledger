package controllers

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"

	"ledger/internal/apperr"
	"ledger/internal/auth"
	"ledger/internal/server/middleware"
	"ledger/internal/views"
)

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
			return Render(c, views.Login("", ""))
		})

		limit := middleware.RateLimit(10, 5*time.Minute, d.Now)
		// 10 failures an hour per account, 500 across all of them.
		failures := middleware.NewBudget(10, 500, time.Hour, d.Now)
		app.Post("/login", limit, func(c *fiber.Ctx) error {
			email := c.FormValue("email")
			key := strings.ToLower(strings.TrimSpace(email))
			if !failures.Take(key) {
				return fiber.NewError(fiber.StatusTooManyRequests, "Too many failed logins. Try again in an hour.")
			}
			userID, err := d.Auth.Authenticate(c.UserContext(), email, c.FormValue("password"))
			if errors.Is(err, auth.ErrBadLogin) {
				c.Status(fiber.StatusUnprocessableEntity)
				return Render(c, views.Login(email, "Wrong email or password."))
			}
			if err != nil {
				return err
			}
			failures.Refund(key)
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
				return Render(c, views.Login(email, "This account is not in any org. Ask the owner to add it."))
			}
			token, err := d.Auth.CreateSession(c.UserContext(), userID, orgs[0].ID, d.Now())
			if err != nil {
				return err
			}
			middleware.SetSessionCookie(c, token, d.SecureCookies)
			return c.Redirect("/", fiber.StatusSeeOther)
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
