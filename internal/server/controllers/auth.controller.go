package controllers

import (
	"context"
	"errors"
	"time"

	"github.com/gofiber/fiber/v2"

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
		app.Post("/login", limit, func(c *fiber.Ctx) error {
			email := c.FormValue("email")
			userID, err := d.Auth.Authenticate(c.UserContext(), email, c.FormValue("password"))
			if errors.Is(err, auth.ErrBadLogin) {
				c.Status(fiber.StatusUnprocessableEntity)
				return Render(c, views.Login(email, "Wrong email or password."))
			}
			if err != nil {
				return err
			}
			// Replace, don't accumulate, this browser's session.
			if err := d.Auth.DeleteSession(c.UserContext(), c.Cookies(middleware.CookieName)); err != nil {
				return err
			}
			token, err := d.Auth.CreateSession(c.UserContext(), userID, d.Now())
			if err != nil {
				return err
			}
			middleware.SetSessionCookie(c, token, d.SecureCookies)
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
