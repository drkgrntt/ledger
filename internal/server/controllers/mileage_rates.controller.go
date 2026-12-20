package controllers

import (
	"github.com/a-h/templ"
	"github.com/gofiber/fiber/v2"

	"ledger/internal/mileage"
	"ledger/internal/views"
)

func init() {
	Register(func(app fiber.Router, d Deps) {
		const base = "/settings/mileage-rates"

		list := func(c *fiber.Ctx, form views.MileageRateForm, msg string) (templ.Component, error) {
			rates, err := mileage.Rates(c.UserContext(), d.DB)
			return views.MileageRateList(rates, form, msg), err
		}
		read := func(c *fiber.Ctx) (views.MileageRateForm, mileage.RateInput, error) {
			f := views.MileageRateForm{From: c.FormValue("effective_from"), Cents: c.FormValue("cents_per_mile")}
			from, err := expensesDate(f.From)
			return f, mileage.RateInput{EffectiveFrom: from, CentsPerMile: f.Cents}, err
		}
		load := func(c *fiber.Ctx) (mileage.Rate, error) {
			id, err := ParamID(c, "id")
			if err != nil {
				return mileage.Rate{}, err
			}
			return mileage.GetRate(c.UserContext(), d.DB, id)
		}

		app.Get(base, func(c *fiber.Ctx) error {
			page, err := list(c, views.MileageRateForm{}, "")
			if err != nil {
				return err
			}
			return Render(c, page)
		})

		app.Post(base, func(c *fiber.Ctx) error {
			form, in, err := read(c)
			if err == nil {
				if _, err = mileage.CreateRate(c.UserContext(), d.DB, in); err == nil {
					return c.Redirect(base, fiber.StatusSeeOther)
				}
			}
			return expensesFormError(c, err, func(msg string) (templ.Component, error) { return list(c, form, msg) })
		})

		app.Get(base+"/:id", func(c *fiber.Ctx) error {
			r, err := load(c)
			if err != nil {
				return err
			}
			form := views.MileageRateForm{From: r.EffectiveFrom.String(), Cents: r.CentsPerMile}
			return Render(c, views.MileageRateEdit(r.ID.String(), form, ""))
		})

		app.Post(base+"/:id", func(c *fiber.Ctx) error {
			r, err := load(c)
			if err != nil {
				return err
			}
			form, in, err := read(c)
			if err == nil {
				if err = mileage.UpdateRate(c.UserContext(), d.DB, r.ID, in); err == nil {
					return c.Redirect(base, fiber.StatusSeeOther)
				}
			}
			return expensesFormError(c, err, func(msg string) (templ.Component, error) {
				return views.MileageRateEdit(r.ID.String(), form, msg), nil
			})
		})

		app.Get(base+"/:id/delete", func(c *fiber.Ctx) error {
			r, err := load(c)
			if err != nil {
				return err
			}
			path := base + "/" + r.ID.String()
			return Render(c, views.ExpensesConfirm("/settings", "Delete mileage rate",
				"Delete the rate starting "+r.EffectiveFrom.String()+"? Deductions will be worked out without it.",
				path+"/delete", path))
		})

		app.Post(base+"/:id/delete", func(c *fiber.Ctx) error {
			r, err := load(c)
			if err != nil {
				return err
			}
			if err := mileage.DeleteRate(c.UserContext(), d.DB, r.ID); err != nil {
				return err
			}
			return c.Redirect(base, fiber.StatusSeeOther)
		})
	})
}
