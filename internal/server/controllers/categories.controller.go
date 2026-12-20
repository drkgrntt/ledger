package controllers

import (
	"github.com/a-h/templ"
	"github.com/gofiber/fiber/v2"

	"ledger/internal/expenses"
	"ledger/internal/views"
)

func init() {
	Register(func(app fiber.Router, d Deps) {
		const base = "/settings/categories"

		list := func(c *fiber.Ctx, form views.CategoryForm, msg string) (templ.Component, error) {
			categories, err := expenses.Categories(c.UserContext(), d.DB)
			return views.CategoryList(categories, form, msg), err
		}
		read := func(c *fiber.Ctx) (views.CategoryForm, expenses.CategoryInput) {
			f := views.CategoryForm{Name: c.FormValue("name"), ScheduleCLine: c.FormValue("schedule_c_line")}
			return f, expenses.CategoryInput{Name: f.Name, ScheduleCLine: f.ScheduleCLine}
		}
		load := func(c *fiber.Ctx) (expenses.Category, error) {
			id, err := ParamID(c, "id")
			if err != nil {
				return expenses.Category{}, err
			}
			return expenses.GetCategory(c.UserContext(), d.DB, id)
		}

		app.Get(base, func(c *fiber.Ctx) error {
			page, err := list(c, views.CategoryForm{}, "")
			if err != nil {
				return err
			}
			return Render(c, page)
		})

		app.Post(base, func(c *fiber.Ctx) error {
			form, in := read(c)
			_, err := expenses.CreateCategory(c.UserContext(), d.DB, in)
			if err == nil {
				return c.Redirect(base, fiber.StatusSeeOther)
			}
			return expensesFormError(c, err, func(msg string) (templ.Component, error) { return list(c, form, msg) })
		})

		app.Get(base+"/:id", func(c *fiber.Ctx) error {
			cat, err := load(c)
			if err != nil {
				return err
			}
			form := views.CategoryForm{Name: cat.Name, ScheduleCLine: cat.ScheduleCLine}
			return Render(c, views.CategoryEdit(cat.ID.String(), form, ""))
		})

		app.Post(base+"/:id", func(c *fiber.Ctx) error {
			cat, err := load(c)
			if err != nil {
				return err
			}
			form, in := read(c)
			if err = expenses.UpdateCategory(c.UserContext(), d.DB, cat.ID, in); err == nil {
				return c.Redirect(base, fiber.StatusSeeOther)
			}
			return expensesFormError(c, err, func(msg string) (templ.Component, error) {
				return views.CategoryEdit(cat.ID.String(), form, msg), nil
			})
		})

		app.Get(base+"/:id/delete", func(c *fiber.Ctx) error {
			cat, err := load(c)
			if err != nil {
				return err
			}
			path := base + "/" + cat.ID.String()
			return Render(c, views.ExpensesConfirm("/settings", "Delete category",
				"Delete the category "+cat.Name+"?", path+"/delete", path))
		})

		app.Post(base+"/:id/delete", func(c *fiber.Ctx) error {
			cat, err := load(c)
			if err != nil {
				return err
			}
			if err = expenses.DeleteCategory(c.UserContext(), d.DB, cat.ID); err == nil {
				return c.Redirect(base, fiber.StatusSeeOther)
			}
			return expensesFormError(c, err, func(msg string) (templ.Component, error) {
				return views.CategoryEdit(cat.ID.String(), views.CategoryForm{Name: cat.Name, ScheduleCLine: cat.ScheduleCLine}, msg), nil
			})
		})
	})
}
