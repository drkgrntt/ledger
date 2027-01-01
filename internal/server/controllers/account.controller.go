package controllers

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/a-h/templ"
	"github.com/drkgrntt/appkit/account"
	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"

	"ledger/internal/apperr"
	"ledger/internal/auth"
	"ledger/internal/demo"
	"ledger/internal/server/middleware"
	"ledger/internal/views"
)

func init() {
	Register(func(app fiber.Router, d Deps) {
		// Whose account this is comes from the session, never from the form.
		// Guessing the current password from a stolen session is capped per user.
		guesses := middleware.NewBudget(10, 10, time.Hour, d.Now)

		page := func(c *fiber.Ctx, data views.AccountData) (err error) {
			if data.Email, err = d.Auth.Email(c.UserContext(), middleware.UserID(c)); err != nil {
				return err
			}
			data.Demo = middleware.UserID(c) == demo.UserID
			data.MailOn = d.Mail != nil
			return Render(c, views.Account(data))
		}

		// Forgot password, change email and sign out everywhere.
		account.Mount(app, account.Config{
			DB: d.DB, Mail: d.Mail, Now: d.Now, BaseURL: d.BaseURL, App: "ledger", Tasks: d.Tasks,
			Blocked: []uuid.UUID{demo.UserID},
			// Signing out everywhere disconnects apps too. A new password does
			// that by a trigger.
			EndSessions: func(ctx context.Context, tx *sql.Tx, userID uuid.UUID) error {
				if err := d.Auth.EndSessions(ctx, tx, userID); err != nil {
					return err
				}
				return d.OAuth.RevokeUser(ctx, tx, userID)
			},
			OnReset:      d.Auth.EndSessions,
			ResetNote:    "Your API tokens still work. Ask an owner to review them on the Tokens page.",
			SignedIn:     signedIn(d),
			UserID:       middleware.UserID,
			ClearSession: func(c *fiber.Ctx) { middleware.ClearSessionCookie(c, d.SecureCookies) },
			Page: func(c *fiber.Ctx, title string, body templ.Component) error {
				return Render(c, views.SignedOut(title, body))
			},
			AccountPage: func(c *fiber.Ctx, errText, message string) error {
				return page(c, views.AccountData{EmailError: errText, EmailMessage: message})
			},
		})

		app.Get("/account", func(c *fiber.Ctx) error { return page(c, views.AccountData{}) })

		app.Post("/account", func(c *fiber.Ctx) error {
			userID := middleware.UserID(c)
			key := userID.String()
			if !guesses.Take(key, key) {
				return fiber.NewError(fiber.StatusTooManyRequests, "Too many tries. Try again in an hour.")
			}
			current, next := c.FormValue("current_password"), c.FormValue("new_password")
			refuse := func(message string) error {
				guesses.Refund(key, key) // only a wrong current password counts as a guess
				c.Status(fiber.StatusUnprocessableEntity)
				return page(c, views.AccountData{Error: message})
			}
			if next != c.FormValue("confirm_password") {
				return refuse("The new passwords do not match.")
			}
			err := d.Auth.ChangePassword(c.UserContext(), userID, current, next)
			if errors.Is(err, auth.ErrWrongPassword) {
				c.Status(fiber.StatusUnprocessableEntity)
				return page(c, views.AccountData{Error: "The current password is wrong."})
			}
			if msg, ok := apperr.Message(err); ok {
				return refuse(msg)
			}
			if err != nil {
				return err
			}
			guesses.Refund(key, key)
			// Every session is gone, a copied cookie's too. Sign this browser back in.
			token, err := d.Auth.CreateSession(c.UserContext(), userID, middleware.OrgID(c), d.Now())
			if err != nil {
				return err
			}
			middleware.SetSessionCookie(c, token, d.SecureCookies)
			return page(c, views.AccountData{Message: "Password changed."})
		})
	})
}
