package controllers

import (
	"errors"

	"github.com/gofiber/fiber/v2"

	"ledger/internal/apperr"
	"ledger/internal/auth"
	"ledger/internal/demo"
	"ledger/internal/server/middleware"
	"ledger/internal/views"
)

func init() {
	Register(func(app fiber.Router, d Deps) {
		const base = "/settings/members"

		// Members decide who can reach the org's data, so only an owner manages
		// them. Every route below, POSTs included, sits behind this gate and the
		// global session and same-origin checks.
		app.Use(base, middleware.RequireOwner(d))

		page := func(c *fiber.Ctx, errMsg string) error {
			members, err := d.Auth.Members(c.UserContext(), middleware.OrgID(c))
			if err != nil {
				return err
			}
			loc, err := d.Settings.Location(c.UserContext())
			if err != nil {
				return err
			}
			if errMsg != "" {
				c.Status(fiber.StatusUnprocessableEntity)
			}
			return Render(c, views.Members(views.MembersData{
				Members: members, Me: middleware.UserID(c), OrgID: middleware.OrgID(c), Error: errMsg,
				Location: loc,
				Invites:  d.Mail != nil && middleware.OrgID(c) != demo.OrgID,
			}))
		}

		// find looks the person up in the signed-in org only, so another org's
		// id is the same 404 as one that does not exist.
		find := func(c *fiber.Ctx) (auth.Member, error) {
			id, err := ParamID(c, "id")
			if err != nil {
				return auth.Member{}, err
			}
			members, err := d.Auth.Members(c.UserContext(), middleware.OrgID(c))
			if err != nil {
				return auth.Member{}, err
			}
			for _, m := range members {
				if m.UserID == id {
					return m, nil
				}
			}
			return auth.Member{}, apperr.ErrNotFound
		}

		// done turns the service's answer into a redirect or the page with a message.
		done := func(c *fiber.Ctx, err error) error {
			if errors.Is(err, auth.ErrNotOwner) {
				return fiber.NewError(fiber.StatusForbidden, "Only an owner of this org can do that.")
			}
			if msg, ok := apperr.Message(err); ok {
				return page(c, msg)
			}
			if err != nil {
				return err
			}
			return c.Redirect(base, fiber.StatusSeeOther)
		}

		app.Get(base, func(c *fiber.Ctx) error { return page(c, "") })

		app.Post(base+"/:id/role", func(c *fiber.Ctx) error {
			m, err := find(c)
			if err != nil {
				return err
			}
			return done(c, d.Auth.ChangeMemberRole(c.UserContext(), middleware.UserID(c), middleware.OrgID(c), m.UserID, c.FormValue("role")))
		})

		app.Get(base+"/:id/remove", func(c *fiber.Ctx) error {
			m, err := find(c)
			if err != nil {
				return err
			}
			return Render(c, views.MemberRemoveConfirm(m.UserID, m.Email))
		})

		app.Post(base+"/:id/remove", func(c *fiber.Ctx) error {
			m, err := find(c)
			if err != nil {
				return err
			}
			_, err = d.Auth.RemoveMember(c.UserContext(), middleware.UserID(c), middleware.OrgID(c), m.UserID, d.Now())
			return done(c, err)
		})
	})
}
