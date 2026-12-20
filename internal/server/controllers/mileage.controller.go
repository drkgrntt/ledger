package controllers

import (
	"net/url"
	"strconv"

	"github.com/a-h/templ"
	"github.com/gofiber/fiber/v2"

	"ledger/internal/apperr"
	"ledger/internal/dates"
	"ledger/internal/mileage"
	"ledger/internal/views"
)

func init() {
	Register(func(app fiber.Router, d Deps) {
		app.Get("/mileage", func(c *fiber.Ctx) error { return mileageList(c, d) })

		app.Get("/mileage/new", func(c *fiber.Ctx) error {
			today, err := expensesToday(c.UserContext(), d)
			if err != nil {
				return err
			}
			options, err := expensesClients(c.UserContext(), d.DB, "", false)
			if err != nil {
				return err
			}
			return Render(c, views.MileageNew(views.MileageForm{Date: today.String()}, options, ""))
		})

		app.Post("/mileage", func(c *fiber.Ctx) error {
			form := mileageReadForm(c)
			in, err := mileageInput(form)
			if err == nil {
				if _, err = mileage.Create(c.UserContext(), d.DB, in); err == nil {
					return c.Redirect("/mileage?year="+strconv.Itoa(in.DrivenOn.Time().Year()), fiber.StatusSeeOther)
				}
			}
			return expensesFormError(c, err, func(msg string) (templ.Component, error) {
				options, err := expensesClients(c.UserContext(), d.DB, form.ClientID, false)
				return views.MileageNew(form, options, msg), err
			})
		})

		app.Get("/mileage/:id", func(c *fiber.Ctx) error {
			id, err := ParamID(c, "id")
			if err != nil {
				return err
			}
			t, err := mileage.Get(c.UserContext(), d.DB, id)
			if err != nil {
				return err
			}
			form := views.MileageForm{
				Date: t.DrivenOn.String(), Miles: t.Miles, Origin: t.Origin, Destination: t.Destination,
				Purpose: t.Purpose, ClientID: expensesIDString(t.ClientID),
			}
			options, err := expensesClients(c.UserContext(), d.DB, form.ClientID, false)
			if err != nil {
				return err
			}
			return Render(c, views.MileageEdit(id.String(), form, options, ""))
		})

		app.Post("/mileage/:id", func(c *fiber.Ctx) error {
			id, err := ParamID(c, "id")
			if err != nil {
				return err
			}
			if _, err := mileage.Get(c.UserContext(), d.DB, id); err != nil {
				return err
			}
			form := mileageReadForm(c)
			in, err := mileageInput(form)
			if err == nil {
				if err = mileage.Update(c.UserContext(), d.DB, id, in); err == nil {
					return c.Redirect("/mileage?year="+strconv.Itoa(in.DrivenOn.Time().Year()), fiber.StatusSeeOther)
				}
			}
			return expensesFormError(c, err, func(msg string) (templ.Component, error) {
				options, err := expensesClients(c.UserContext(), d.DB, form.ClientID, false)
				return views.MileageEdit(id.String(), form, options, msg), err
			})
		})

		app.Get("/mileage/:id/delete", func(c *fiber.Ctx) error {
			id, err := ParamID(c, "id")
			if err != nil {
				return err
			}
			t, err := mileage.Get(c.UserContext(), d.DB, id)
			if err != nil {
				return err
			}
			path := "/mileage/" + id.String()
			return Render(c, views.ExpensesConfirm("/mileage", "Delete trip",
				"Delete the "+t.Miles+" mile trip on "+t.DrivenOn.String()+"? This can't be undone.",
				path+"/delete", path))
		})

		app.Post("/mileage/:id/delete", func(c *fiber.Ctx) error {
			id, err := ParamID(c, "id")
			if err != nil {
				return err
			}
			if err := mileage.Delete(c.UserContext(), d.DB, id); err != nil {
				return err
			}
			return c.Redirect("/mileage", fiber.StatusSeeOther)
		})
	})
}

func mileageList(c *fiber.Ctx, d Deps) error {
	ctx := c.UserContext()
	today, err := expensesToday(ctx, d)
	if err != nil {
		return err
	}
	v := views.MileageList{Year: c.Query("year", strconv.Itoa(today.Time().Year()))}
	// A non-number becomes 0, which List rejects with a message.
	year, _ := strconv.Atoi(v.Year)
	v.Page, err = mileage.List(ctx, d.DB, year, c.QueryInt("page", 1))
	if msg, ok := apperr.Message(err); ok {
		c.Status(fiber.StatusUnprocessableEntity)
		v.Error = msg
		return Render(c, views.MileageTrips(v))
	}
	if err != nil {
		return err
	}
	if v.Deduction, err = mileage.Deduct(ctx, d.DB, dates.New(year, 1, 1), dates.New(year, 12, 31)); err != nil {
		return err
	}
	v.PrevURL, v.NextURL = expensesPageURLs("/mileage", url.Values{"year": {v.Year}}, v.Page.Page, v.Page.Pages)
	return Render(c, views.MileageTrips(v))
}

func mileageReadForm(c *fiber.Ctx) views.MileageForm {
	return views.MileageForm{
		Date: c.FormValue("date"), Miles: c.FormValue("miles"), Origin: c.FormValue("origin"),
		Destination: c.FormValue("destination"), Purpose: c.FormValue("purpose"), ClientID: c.FormValue("client"),
	}
}

func mileageInput(f views.MileageForm) (in mileage.TripInput, err error) {
	in.Miles, in.Origin, in.Destination, in.Purpose = f.Miles, f.Origin, f.Destination, f.Purpose
	if in.ClientID, err = expensesID(f.ClientID); err != nil {
		return in, err
	}
	in.DrivenOn, err = expensesDate(f.Date)
	return in, err
}
