package controllers

import (
	"strings"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"

	"ledger/internal/apperr"
	"ledger/internal/clients"
	"ledger/internal/money"
	"ledger/internal/views"
)

func clientsForm(c *fiber.Ctx) views.ClientForm {
	return views.ClientForm{
		Name: c.FormValue("name"), Contact: c.FormValue("contact"), Email: c.FormValue("email"),
		Address: c.FormValue("address"), Rate: c.FormValue("rate"),
	}
}

func clientsRate(s string) (int64, error) {
	cents, err := money.Parse(s)
	if err != nil {
		return 0, apperr.Invalid("Enter the rate in dollars, such as 125 or 125.50.")
	}
	return cents, nil
}

func clientsInput(f views.ClientForm) (clients.Input, error) {
	in := clients.Input{Name: f.Name, Contact: f.Contact, Email: f.Email, Address: f.Address}
	if strings.TrimSpace(f.Rate) == "" {
		return in, nil
	}
	var err error
	in.DefaultRateCents, err = clientsRate(f.Rate)
	return in, err
}

func clientsProjectForm(c *fiber.Ctx) views.ClientProjectForm {
	return views.ClientProjectForm{Name: c.FormValue("name"), Rate: c.FormValue("rate")}
}

func clientsProjectInput(clientID uuid.UUID, f views.ClientProjectForm) (clients.ProjectInput, error) {
	in := clients.ProjectInput{ClientID: clientID, Name: f.Name}
	if strings.TrimSpace(f.Rate) == "" {
		return in, nil
	}
	cents, err := clientsRate(f.Rate)
	in.RateCents = &cents
	return in, err
}

// clientsFail re-renders a form for the user's mistakes and passes other errors on.
func clientsFail(c *fiber.Ctx, err error, render func(message string) error) error {
	msg, ok := apperr.Message(err)
	if !ok {
		return err
	}
	c.Status(fiber.StatusUnprocessableEntity)
	return render(msg)
}

func init() {
	Register(func(app fiber.Router, d Deps) {
		show := func(c *fiber.Ctx, id uuid.UUID, f views.ClientProjectForm, message string) error {
			client, err := clients.Get(c.UserContext(), d.DB, id)
			if err != nil {
				return err
			}
			projects, err := clients.ListProjects(c.UserContext(), d.DB, id, true)
			if err != nil {
				return err
			}
			return Render(c, views.ClientShow(client, projects, f, message))
		}

		app.Get("/clients", func(c *fiber.Ctx) error {
			archived := c.Query("archived") == "1"
			list, err := clients.List(c.UserContext(), d.DB, archived)
			if err != nil {
				return err
			}
			return Render(c, views.Clients(list, archived))
		})

		// Before /clients/:id, which would otherwise take "new" as an id.
		app.Get("/clients/new", func(c *fiber.Ctx) error {
			return Render(c, views.ClientEdit("New client", "/clients", "/clients", views.ClientForm{}, ""))
		})

		app.Post("/clients", func(c *fiber.Ctx) error {
			f := clientsForm(c)
			in, err := clientsInput(f)
			var created clients.Client
			if err == nil {
				created, err = clients.Create(c.UserContext(), d.DB, in)
			}
			if err != nil {
				return clientsFail(c, err, func(msg string) error {
					return Render(c, views.ClientEdit("New client", "/clients", "/clients", f, msg))
				})
			}
			return c.Redirect("/clients/"+created.ID.String(), fiber.StatusSeeOther)
		})

		app.Get("/clients/:id", func(c *fiber.Ctx) error {
			id, err := ParamID(c, "id")
			if err != nil {
				return err
			}
			return show(c, id, views.ClientProjectForm{}, "")
		})

		app.Get("/clients/:id/edit", func(c *fiber.Ctx) error {
			id, err := ParamID(c, "id")
			if err != nil {
				return err
			}
			client, err := clients.Get(c.UserContext(), d.DB, id)
			if err != nil {
				return err
			}
			path := "/clients/" + id.String()
			return Render(c, views.ClientEdit("Edit client", path, path, views.ClientForm{
				Name: client.Name, Contact: client.Contact, Email: client.Email, Address: client.Address,
				Rate: money.Format(client.DefaultRateCents),
			}, ""))
		})

		app.Post("/clients/:id", func(c *fiber.Ctx) error {
			id, err := ParamID(c, "id")
			if err != nil {
				return err
			}
			path := "/clients/" + id.String()
			f := clientsForm(c)
			in, err := clientsInput(f)
			if err == nil {
				err = clients.Update(c.UserContext(), d.DB, id, in)
			}
			if err != nil {
				return clientsFail(c, err, func(msg string) error {
					return Render(c, views.ClientEdit("Edit client", path, path, f, msg))
				})
			}
			return c.Redirect(path, fiber.StatusSeeOther)
		})

		app.Post("/clients/:id/archive", func(c *fiber.Ctx) error {
			id, err := ParamID(c, "id")
			if err != nil {
				return err
			}
			if err := clients.Archive(c.UserContext(), d.DB, id); err != nil {
				return err
			}
			return c.Redirect("/clients/"+id.String(), fiber.StatusSeeOther)
		})

		app.Post("/clients/:id/unarchive", func(c *fiber.Ctx) error {
			id, err := ParamID(c, "id")
			if err != nil {
				return err
			}
			if err := clients.Unarchive(c.UserContext(), d.DB, id); err != nil {
				return err
			}
			return c.Redirect("/clients/"+id.String(), fiber.StatusSeeOther)
		})

		app.Post("/clients/:id/projects", func(c *fiber.Ctx) error {
			id, err := ParamID(c, "id")
			if err != nil {
				return err
			}
			f := clientsProjectForm(c)
			in, err := clientsProjectInput(id, f)
			if err == nil {
				_, err = clients.CreateProject(c.UserContext(), d.DB, in)
			}
			if err != nil {
				return clientsFail(c, err, func(msg string) error { return show(c, id, f, msg) })
			}
			return c.Redirect("/clients/"+id.String(), fiber.StatusSeeOther)
		})

		project := func(c *fiber.Ctx) (clients.Project, error) {
			id, err := ParamID(c, "id")
			if err != nil {
				return clients.Project{}, err
			}
			return clients.GetProject(c.UserContext(), d.DB, id)
		}

		app.Get("/projects/:id/edit", func(c *fiber.Ctx) error {
			p, err := project(c)
			if err != nil {
				return err
			}
			f := views.ClientProjectForm{Name: p.Name}
			if p.RateCents != nil {
				f.Rate = money.Format(*p.RateCents)
			}
			return Render(c, views.ClientProjectEdit(p, f, ""))
		})

		app.Post("/projects/:id", func(c *fiber.Ctx) error {
			p, err := project(c)
			if err != nil {
				return err
			}
			f := clientsProjectForm(c)
			in, err := clientsProjectInput(p.ClientID, f)
			if err == nil {
				err = clients.UpdateProject(c.UserContext(), d.DB, p.ID, in)
			}
			if err != nil {
				return clientsFail(c, err, func(msg string) error {
					return Render(c, views.ClientProjectEdit(p, f, msg))
				})
			}
			return c.Redirect("/clients/"+p.ClientID.String(), fiber.StatusSeeOther)
		})

		app.Post("/projects/:id/archive", func(c *fiber.Ctx) error {
			p, err := project(c)
			if err != nil {
				return err
			}
			if err := clients.ArchiveProject(c.UserContext(), d.DB, p.ID); err != nil {
				return err
			}
			return c.Redirect("/clients/"+p.ClientID.String(), fiber.StatusSeeOther)
		})
	})
}
