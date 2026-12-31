package controllers

import (
	"context"
	"database/sql"
	"strconv"
	"strings"

	"github.com/a-h/templ"
	"github.com/gofiber/fiber/v2"

	"ledger/internal/apperr"
	"ledger/internal/expenses"
	"ledger/internal/money"
	"ledger/internal/views"
)

func init() {
	Register(func(app fiber.Router, d Deps) {
		app.Get("/recurring", func(c *fiber.Ctx) error {
			rules, err := expenses.Rules(c.UserContext(), d.DB)
			if err != nil {
				return err
			}
			return Render(c, views.RecurringList(rules))
		})

		app.Get("/recurring/new", func(c *fiber.Ctx) error {
			today, err := expensesToday(c.UserContext(), d)
			if err != nil {
				return err
			}
			choices, err := expensesChoices(c.UserContext(), d.DB, "")
			if err != nil {
				return err
			}
			form := views.RecurringForm{Frequency: expenses.Monthly, Interval: "1", Start: today.String(), CategoryID: onlyOption(choices.Categories)}
			return Render(c, views.RecurringNew(form, choices, ""))
		})

		app.Post("/recurring", func(c *fiber.Ctx) error {
			form := recurringReadForm(c)
			in, err := recurringInput(form)
			if err == nil {
				if _, err = expenses.CreateRule(c.UserContext(), d.DB, in); err == nil {
					return c.Redirect("/recurring", fiber.StatusSeeOther)
				}
			}
			return expensesFormError(c, err, func(msg string) (templ.Component, error) {
				choices, err := expensesChoices(c.UserContext(), d.DB, form.ClientID)
				return views.RecurringNew(form, choices, msg), err
			})
		})

		app.Get("/recurring/:id", func(c *fiber.Ctx) error {
			r, err := recurringRule(c, d.DB)
			if err != nil {
				return err
			}
			page, err := recurringEditPage(c.UserContext(), d.DB, r, recurringFormOf(r), "")
			if err != nil {
				return err
			}
			return Render(c, page)
		})

		app.Post("/recurring/:id", func(c *fiber.Ctx) error {
			r, err := recurringRule(c, d.DB)
			if err != nil {
				return err
			}
			form := recurringReadForm(c)
			in, err := recurringInput(form)
			if err == nil {
				if err = expenses.UpdateRule(c.UserContext(), d.DB, r.ID, in); err == nil {
					return c.Redirect("/recurring", fiber.StatusSeeOther)
				}
			}
			return expensesFormError(c, err, func(msg string) (templ.Component, error) {
				return recurringEditPage(c.UserContext(), d.DB, r, form, msg)
			})
		})

		setActive := func(active bool) fiber.Handler {
			return func(c *fiber.Ctx) error {
				id, err := ParamID(c, "id")
				if err != nil {
					return err
				}
				if err := expenses.SetRuleActive(c.UserContext(), d.DB, id, active); err != nil {
					return err
				}
				return c.Redirect("/recurring/"+id.String(), fiber.StatusSeeOther)
			}
		}
		app.Post("/recurring/:id/pause", setActive(false))
		app.Post("/recurring/:id/resume", setActive(true))

		app.Get("/recurring/:id/delete", func(c *fiber.Ctx) error {
			r, err := recurringRule(c, d.DB)
			if err != nil {
				return err
			}
			path := "/recurring/" + r.ID.String()
			return Render(c, views.ExpensesConfirm("/recurring", "Delete recurring expense",
				"Stop and delete the "+money.Format(r.AmountCents)+" charge from "+r.Vendor+"? Expenses it already made are kept.",
				path+"/delete", path))
		})

		app.Post("/recurring/:id/delete", func(c *fiber.Ctx) error {
			id, err := ParamID(c, "id")
			if err != nil {
				return err
			}
			if err := expenses.DeleteRule(c.UserContext(), d.DB, id); err != nil {
				return err
			}
			return c.Redirect("/recurring", fiber.StatusSeeOther)
		})
	})
}

func recurringRule(c *fiber.Ctx, db *sql.DB) (expenses.Rule, error) {
	id, err := ParamID(c, "id")
	if err != nil {
		return expenses.Rule{}, err
	}
	return expenses.GetRule(c.UserContext(), db, id)
}

func recurringReadForm(c *fiber.Ctx) views.RecurringForm {
	return views.RecurringForm{
		Vendor: c.FormValue("vendor"), CategoryID: c.FormValue("category"), ClientID: c.FormValue("client"),
		Amount: c.FormValue("amount"), Tax: c.FormValue("tax"), Note: c.FormValue("note"),
		Frequency: c.FormValue("frequency"), Interval: c.FormValue("interval"),
		Start: c.FormValue("start"), End: c.FormValue("end"),
	}
}

func recurringFormOf(r expenses.Rule) views.RecurringForm {
	return views.RecurringForm{
		Vendor: r.Vendor, CategoryID: expensesIDString(r.CategoryID), ClientID: expensesIDString(r.ClientID),
		Amount: money.Format(r.AmountCents), Tax: money.Format(r.TaxCents), Note: r.Note,
		Frequency: r.Frequency, Interval: strconv.Itoa(r.Interval),
		Start: r.Anchor.String(), End: r.EndsOn.String(),
	}
}

func recurringInput(f views.RecurringForm) (in expenses.RuleInput, err error) {
	in.Vendor, in.Note, in.Frequency = f.Vendor, f.Note, f.Frequency
	if in.CategoryID, err = expensesID(f.CategoryID); err != nil {
		return in, err
	}
	if in.ClientID, err = expensesID(f.ClientID); err != nil {
		return in, err
	}
	if in.Interval, err = strconv.Atoi(strings.TrimSpace(f.Interval)); err != nil {
		return in, apperr.Invalid("Enter the interval as a whole number.")
	}
	if in.Anchor, err = expensesDate(f.Start); err != nil {
		return in, err
	}
	if in.EndsOn, err = expensesDate(f.End); err != nil {
		return in, err
	}
	in.AmountCents, in.TaxCents, err = expensesAmounts(f.Amount, f.Tax)
	return in, err
}

func recurringEditPage(ctx context.Context, db *sql.DB, r expenses.Rule, f views.RecurringForm, msg string) (templ.Component, error) {
	choices, err := expensesChoices(ctx, db, f.ClientID)
	if err != nil {
		return nil, err
	}
	return views.RecurringEdit(r, f, choices, msg), nil
}
