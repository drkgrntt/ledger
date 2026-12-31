package controllers

import (
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"

	"ledger/internal/apperr"
	"ledger/internal/clients"
	"ledger/internal/dates"
	"ledger/internal/timetracking"
	"ledger/internal/views"
)

// timeID reads an optional id from a form or query. Empty is uuid.Nil and
// garbage is a 404.
func timeID(s string) (uuid.UUID, error) {
	if s == "" {
		return uuid.Nil, nil
	}
	id, err := uuid.Parse(s)
	if err != nil {
		return uuid.Nil, apperr.ErrNotFound
	}
	return id, nil
}

func timeForm(c *fiber.Ctx) views.TimeForm {
	return views.TimeForm{
		ClientID: c.FormValue("client_id"), ProjectID: c.FormValue("project_id"),
		Date: c.FormValue("date"), Duration: c.FormValue("duration"),
		Note: c.FormValue("note"), Billable: c.FormValue("billable") != "",
	}
}

func timeInput(f views.TimeForm) (in timetracking.EntryInput, err error) {
	if in.ClientID, err = timeID(f.ClientID); err != nil {
		return in, err
	}
	if in.ProjectID, err = timeID(f.ProjectID); err != nil {
		return in, err
	}
	if in.WorkDate, err = dates.Parse(f.Date); err != nil {
		return in, apperr.Invalid("Enter a date.")
	}
	if in.DurationSeconds, err = timetracking.ParseDuration(f.Duration); err != nil {
		return in, err
	}
	in.Note, in.Billable = f.Note, f.Billable
	return in, nil
}

// timePickers lists what a form may choose, keeping an entry's current client
// and project even when archived.
func timePickers(c *fiber.Ctx, d Deps, keepClient, keepProject uuid.UUID) (p views.TimePickers, err error) {
	if p.Clients, err = clients.List(c.UserContext(), d.DB, false); err != nil {
		return p, err
	}
	if keepClient != uuid.Nil && !slices.ContainsFunc(p.Clients, func(x clients.Client) bool { return x.ID == keepClient }) {
		kept, err := clients.Get(c.UserContext(), d.DB, keepClient)
		if err != nil {
			return p, err
		}
		p.Clients = append(p.Clients, kept)
	}
	p.Projects, err = clients.PickerProjects(c.UserContext(), d.DB, keepProject)
	return p, err
}

// timeErrors are the messages and typed values of a rejected form.
type timeErrors struct {
	start, new         string
	startForm, newForm *views.TimeForm
}

// timeList renders the time screen for the filter in the query string.
func timeList(c *fiber.Ctx, d Deps, fail timeErrors) error {
	ctx, now := c.UserContext(), d.Now()
	loc, err := d.Settings.Location(ctx)
	if err != nil {
		return err
	}
	today := dates.Today(now, loc)
	year, month, _ := today.Time().Date()
	f := timetracking.Filter{
		From: dates.New(year, month, 1),
		To:   dates.New(year, month+1, 0),
		Page: max(c.QueryInt("page", 1), 1),
	}
	p := views.TimePage{
		New:        views.TimeForm{Date: today.String(), Billable: true},
		StartError: fail.start, NewError: fail.new,
	}
	if fail.startForm != nil {
		p.Start = *fail.startForm
	}
	if fail.newForm != nil {
		p.New = *fail.newForm
	}

	if f.ClientID, err = timeID(c.Query("client")); err != nil {
		return err
	}
	if f.ClientID != uuid.Nil {
		if _, err := clients.Get(ctx, d.DB, f.ClientID); err != nil {
			return err
		}
		p.ClientID = f.ClientID.String()
	}

	// A bad range shows a message and falls back to this month.
	from, to := f.From, f.To
	for _, q := range []struct {
		value string
		into  *dates.Date
	}{{c.Query("from"), &from}, {c.Query("to"), &to}} {
		if q.value == "" {
			continue
		}
		if *q.into, err = dates.Parse(q.value); err != nil {
			p.FilterError = "Enter dates as YYYY-MM-DD."
		}
	}
	if p.FilterError == "" && from.After(to) {
		p.FilterError = "The start date is after the end date."
	}
	if p.FilterError == "" {
		f.From, f.To = from, to
	} else {
		c.Status(fiber.StatusUnprocessableEntity)
	}
	p.From, p.To = f.From.String(), f.To.String()

	running, err := timetracking.Running(ctx, d.DB)
	if err != nil {
		return err
	}
	p.Timer = views.NewTimeTimer(running, now)
	if p.Pickers, err = timePickers(c, d, uuid.Nil, uuid.Nil); err != nil {
		return err
	}
	// New forms start with the client being looked at, else the only one.
	client := p.ClientID
	if client == "" && len(p.Pickers.Clients) == 1 {
		client = p.Pickers.Clients[0].ID.String()
	}
	if fail.startForm == nil {
		p.Start.ClientID = client
	}
	if fail.newForm == nil {
		p.New.ClientID = client
	}
	if p.FilterClients, err = clients.List(ctx, d.DB, true); err != nil {
		return err
	}
	var more bool
	if p.Entries, more, err = timetracking.List(ctx, d.DB, f); err != nil {
		return err
	}
	if p.Totals, err = timetracking.Sum(ctx, d.DB, f); err != nil {
		return err
	}
	pageURL := func(n int) string {
		return "/time?" + url.Values{
			"from": {p.From}, "to": {p.To}, "client": {p.ClientID}, "page": {strconv.Itoa(n)},
		}.Encode()
	}
	if f.Page > 1 {
		p.PrevURL = pageURL(f.Page - 1)
	}
	if more {
		p.NextURL = pageURL(f.Page + 1)
	}
	return Render(c, views.Time(p))
}

// timeSaved returns to the list showing day: the list opens on this month.
func timeSaved(c *fiber.Ctx, d Deps, day dates.Date) error {
	today, err := expensesToday(c.UserContext(), d)
	if err != nil {
		return err
	}
	year, month, _ := day.Time().Date()
	if y, m, _ := today.Time().Date(); y == year && m == month {
		return c.Redirect("/time", fiber.StatusSeeOther)
	}
	return c.Redirect("/time?"+url.Values{
		"from": {dates.New(year, month, 1).String()},
		"to":   {dates.New(year, month+1, 0).String()},
	}.Encode(), fiber.StatusSeeOther)
}

// timeBack is where a timer button returns to. Only known pages are allowed.
func timeBack(c *fiber.Ctx) string {
	if c.FormValue("back") == "/" {
		return "/"
	}
	return "/time"
}

func init() {
	Register(func(app fiber.Router, d Deps) {
		app.Get("/time", func(c *fiber.Ctx) error {
			return timeList(c, d, timeErrors{})
		})

		app.Post("/time", func(c *fiber.Ctx) error {
			f := timeForm(c)
			in, err := timeInput(f)
			if err == nil {
				_, err = timetracking.Create(c.UserContext(), d.DB, in)
			}
			if msg, ok := apperr.Message(err); ok {
				c.Status(fiber.StatusUnprocessableEntity)
				return timeList(c, d, timeErrors{new: msg, newForm: &f})
			}
			if err != nil {
				return err
			}
			return timeSaved(c, d, in.WorkDate)
		})

		app.Post("/time/timer/start", func(c *fiber.Ctx) error {
			f := timeForm(c)
			var in timetracking.StartInput
			var err error
			if in.ClientID, err = timeID(f.ClientID); err != nil {
				return err
			}
			if in.ProjectID, err = timeID(f.ProjectID); err != nil {
				return err
			}
			in.Note = f.Note
			var loc *time.Location
			if loc, err = d.Settings.Location(c.UserContext()); err != nil {
				return err
			}
			_, err = timetracking.Start(c.UserContext(), d.DB, in, d.Now(), loc)
			if msg, ok := apperr.Message(err); ok {
				c.Status(fiber.StatusUnprocessableEntity)
				return timeList(c, d, timeErrors{start: msg, startForm: &f})
			}
			if err != nil {
				return err
			}
			return c.Redirect("/time", fiber.StatusSeeOther)
		})

		timer := func(change func(c *fiber.Ctx, id uuid.UUID) error) fiber.Handler {
			return func(c *fiber.Ctx) error {
				id, err := ParamID(c, "id")
				if err != nil {
					return err
				}
				err = change(c, id)
				if msg, ok := apperr.Message(err); ok {
					c.Status(fiber.StatusUnprocessableEntity)
					return timeList(c, d, timeErrors{start: msg})
				}
				if err != nil {
					return err
				}
				return c.Redirect(timeBack(c), fiber.StatusSeeOther)
			}
		}
		app.Post("/time/timer/:id/stop", timer(func(c *fiber.Ctx, id uuid.UUID) error {
			return timetracking.Stop(c.UserContext(), d.DB, id, d.Now())
		}))
		app.Post("/time/timer/:id/discard", timer(func(c *fiber.Ctx, id uuid.UUID) error {
			return timetracking.Discard(c.UserContext(), d.DB, id)
		}))

		entry := func(c *fiber.Ctx) (timetracking.Entry, error) {
			id, err := ParamID(c, "id")
			if err != nil {
				return timetracking.Entry{}, err
			}
			return timetracking.Get(c.UserContext(), d.DB, id)
		}
		edit := func(c *fiber.Ctx, e timetracking.Entry, f views.TimeForm, message string) error {
			p, err := timePickers(c, d, e.ClientID, e.ProjectID)
			if err != nil {
				return err
			}
			return Render(c, views.TimeEdit(e.ID.String(), e.LoggedBy, f, p, message))
		}

		app.Get("/time/:id/edit", func(c *fiber.Ctx) error {
			e, err := entry(c)
			if err != nil {
				return err
			}
			f := views.TimeForm{
				ClientID: e.ClientID.String(), Date: e.WorkDate.String(),
				Duration: timetracking.FormatDuration(e.DurationSeconds), Note: e.Note, Billable: e.Billable,
			}
			if e.ProjectID != uuid.Nil {
				f.ProjectID = e.ProjectID.String()
			}
			return edit(c, e, f, "")
		})

		app.Post("/time/:id", func(c *fiber.Ctx) error {
			e, err := entry(c)
			if err != nil {
				return err
			}
			f := timeForm(c)
			in, err := timeInput(f)
			if err == nil {
				err = timetracking.Update(c.UserContext(), d.DB, e.ID, in)
			}
			if msg, ok := apperr.Message(err); ok {
				c.Status(fiber.StatusUnprocessableEntity)
				return edit(c, e, f, msg)
			}
			if err != nil {
				return err
			}
			return timeSaved(c, d, in.WorkDate)
		})

		app.Post("/time/:id/delete", func(c *fiber.Ctx) error {
			id, err := ParamID(c, "id")
			if err != nil {
				return err
			}
			// A locked entry surfaces as a 422 from the error handler.
			if err := timetracking.Delete(c.UserContext(), d.DB, id); err != nil {
				return err
			}
			return c.Redirect("/time", fiber.StatusSeeOther)
		})
	})
}
