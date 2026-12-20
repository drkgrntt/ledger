package controllers

import (
	"github.com/gofiber/fiber/v2"

	"ledger/internal/dates"
	"ledger/internal/reports"
	"ledger/internal/timetracking"
	"ledger/internal/views"
)

func init() {
	Register(func(app fiber.Router, d Deps) {
		app.Get("/", func(c *fiber.Ctx) error {
			ctx := c.UserContext()
			running, err := timetracking.Running(ctx, d.DB)
			if err != nil {
				return err
			}
			today, err := reportsToday(ctx, d)
			if err != nil {
				return err
			}
			data := views.DashboardData{Timer: views.NewTimeTimer(running, d.Now())}
			if data.Open, err = reports.OpenInvoices(ctx, d.DB, today); err != nil {
				return err
			}
			if data.Unbilled, err = reports.UnbilledTime(ctx, d.DB); err != nil {
				return err
			}

			year, month, _ := today.Time().Date()
			thisYear, err := reports.Monthly(ctx, d.DB, reports.Year(year))
			if err != nil {
				return err
			}
			data.Month = thisYear[month-1]
			data.YearIncomeCents, data.YearExpenseCents = reports.SumMonths(thisYear)

			// The chart covers the last 12 months, which can start last year.
			data.Months, err = reports.Monthly(ctx, d.DB, reports.Range{
				From: dates.New(year, month-11, 1),
				To:   dates.New(year, month+1, 0),
			})
			if err != nil {
				return err
			}
			return Render(c, views.Dashboard(data))
		})
	})
}
