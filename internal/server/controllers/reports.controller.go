package controllers

import (
	"bytes"
	"context"
	"io"
	"strconv"

	"github.com/a-h/templ"
	"github.com/gofiber/fiber/v2"

	"ledger/internal/apperr"
	"ledger/internal/dates"
	"ledger/internal/reports"
	"ledger/internal/views"
)

func init() {
	Register(func(app fiber.Router, d Deps) {
		reportsRanged(app, d, "/reports", "profit-and-loss", "/reports/profit-and-loss.csv",
			func(c *fiber.Ctx, form views.ReportForm, r reports.Range) (reportsResult, error) {
				p, err := reports.PnL(c.UserContext(), d.DB, r)
				return reportsResult{views.ReportsPnL(form, p), p.WriteCSV}, err
			})

		reportsRanged(app, d, "/reports/hours", "hours", "/reports/hours.csv",
			func(c *fiber.Ctx, form views.ReportForm, r reports.Range) (reportsResult, error) {
				h, err := reports.HoursByClient(c.UserContext(), d.DB, r)
				return reportsResult{views.ReportsHours(form, h), h.WriteCSV}, err
			})

		reportsRanged(app, d, "/reports/monthly", "monthly", "/reports/monthly.csv",
			func(c *fiber.Ctx, form views.ReportForm, r reports.Range) (reportsResult, error) {
				months, err := reports.Monthly(c.UserContext(), d.DB, r)
				return reportsResult{views.ReportsMonthly(form, months), func(w io.Writer) error {
					return reports.WriteMonthlyCSV(w, months)
				}}, err
			})

		app.Get("/reports/outstanding", func(c *fiber.Ctx) error {
			open, err := reportsOpen(c.UserContext(), d)
			if err != nil {
				return err
			}
			return Render(c, views.ReportsOutstanding(open))
		})

		app.Get("/reports/outstanding.csv", func(c *fiber.Ctx) error {
			open, err := reportsOpen(c.UserContext(), d)
			if err != nil {
				return err
			}
			return reportsCSV(c, "outstanding.csv", open.WriteCSV)
		})
	})
}

type reportsResult struct {
	page templ.Component
	csv  func(io.Writer) error
}

// reportsRanged adds a date ranged report and its CSV. A bad range re-renders
// the form on the page, and is a plain 422 on the CSV.
func reportsRanged(app fiber.Router, d Deps, path, name, csvPath string,
	load func(*fiber.Ctx, views.ReportForm, reports.Range) (reportsResult, error)) {
	handle := func(c *fiber.Ctx, asCSV bool) error {
		today, err := reportsToday(c.UserContext(), d)
		if err != nil {
			return err
		}
		form, r, err := reportsRange(c, today)
		form.Path, form.CSVPath, form.ThisYear = path, csvPath, today.Time().Year()
		var result reportsResult
		if err == nil {
			result, err = load(c, form, r)
		}
		if msg, ok := apperr.Message(err); ok && !asCSV {
			form.Error = msg
			c.Status(fiber.StatusUnprocessableEntity)
			return Render(c, views.ReportsInvalid(form))
		}
		if err != nil {
			return err
		}
		if asCSV {
			return reportsCSV(c, name+"-"+r.From.String()+"-to-"+r.To.String()+".csv", result.csv)
		}
		return Render(c, result.page)
	}
	app.Get(path, func(c *fiber.Ctx) error { return handle(c, false) })
	app.Get(csvPath, func(c *fiber.Ctx) error { return handle(c, true) })
}

// reportsRange reads from and to, else year, else this year.
func reportsRange(c *fiber.Ctx, today dates.Date) (views.ReportForm, reports.Range, error) {
	form := views.ReportForm{From: c.Query("from"), To: c.Query("to"), Year: c.Query("year")}
	if form.From == "" && form.To == "" {
		year := today.Time().Year()
		if form.Year != "" {
			n, err := strconv.Atoi(form.Year)
			if err != nil || !reports.ValidYear(n) {
				return form, reports.Range{}, apperr.Invalid("Enter a year, such as 2026.")
			}
			year = n
		}
		r := reports.Year(year)
		form.Year, form.From, form.To = strconv.Itoa(year), r.From.String(), r.To.String()
		return form, r, nil
	}
	form.Year = ""
	from, errFrom := dates.Parse(form.From)
	to, errTo := dates.Parse(form.To)
	if errFrom != nil || errTo != nil {
		return form, reports.Range{}, apperr.Invalid("Choose a start and end date.")
	}
	r := reports.Range{From: from, To: to}
	return form, r, r.Check()
}

func reportsToday(ctx context.Context, d Deps) (dates.Date, error) {
	loc, err := d.Settings.Location(ctx)
	if err != nil {
		return dates.Date{}, err
	}
	return dates.Today(d.Now(), loc), nil
}

func reportsOpen(ctx context.Context, d Deps) (reports.Outstanding, error) {
	today, err := reportsToday(ctx, d)
	if err != nil {
		return reports.Outstanding{}, err
	}
	return reports.OpenInvoices(ctx, d.DB, today)
}

// reportsCSV sends a report that is already in memory.
func reportsCSV(c *fiber.Ctx, filename string, write func(io.Writer) error) error {
	var buf bytes.Buffer
	if err := write(&buf); err != nil {
		return err
	}
	c.Attachment(filename)
	return c.Send(buf.Bytes())
}
