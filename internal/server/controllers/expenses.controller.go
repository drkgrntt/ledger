package controllers

import (
	"context"
	"database/sql"
	"io"
	"net/url"
	"strconv"
	"strings"

	"github.com/a-h/templ"
	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"

	"ledger/internal/apperr"
	"ledger/internal/clients"
	"ledger/internal/dates"
	"ledger/internal/expenses"
	"ledger/internal/money"
	"ledger/internal/views"
)

func init() {
	Register(func(app fiber.Router, d Deps) {
		app.Get("/expenses", func(c *fiber.Ctx) error { return expensesList(c, d) })

		app.Get("/expenses/new", func(c *fiber.Ctx) error {
			today, err := expensesToday(c.UserContext(), d)
			if err != nil {
				return err
			}
			choices, err := expensesChoices(c.UserContext(), d.DB, "")
			if err != nil {
				return err
			}
			form := views.ExpenseForm{Date: today.String(), CategoryID: onlyOption(choices.Categories)}
			if choices.Payers, err = expensesPayers(c.UserContext(), d.DB, uuid.Nil, ""); err != nil {
				return err
			}
			return Render(c, views.ExpensesNew(form, choices, ""))
		})

		app.Post("/expenses", func(c *fiber.Ctx) error {
			form := expensesReadForm(c)
			in, err := expensesInput(form)
			if err == nil {
				var id uuid.UUID
				if id, err = expenses.Create(c.UserContext(), d.DB, in); err == nil {
					return c.Redirect("/expenses/"+id.String(), fiber.StatusSeeOther)
				}
			}
			return expensesFormError(c, err, func(msg string) (templ.Component, error) {
				choices, err := expensesChoices(c.UserContext(), d.DB, form.ClientID)
				if err == nil {
					choices.Payers, err = expensesPayers(c.UserContext(), d.DB, uuid.Nil, "")
				}
				return views.ExpensesNew(form, choices, msg), err
			})
		})

		app.Get("/expenses/:id", func(c *fiber.Ctx) error {
			id, err := ParamID(c, "id")
			if err != nil {
				return err
			}
			e, err := expenses.Get(c.UserContext(), d.DB, id)
			if err != nil {
				return err
			}
			page, err := expensesEditPage(c.UserContext(), d.DB, e, expensesFormOf(e), "")
			if err != nil {
				return err
			}
			return Render(c, page)
		})

		app.Post("/expenses/:id", func(c *fiber.Ctx) error {
			id, err := ParamID(c, "id")
			if err != nil {
				return err
			}
			e, err := expenses.Get(c.UserContext(), d.DB, id)
			if err != nil {
				return err
			}
			form := expensesReadForm(c)
			in, err := expensesInput(form)
			if err == nil {
				if err = expenses.Update(c.UserContext(), d.DB, id, in); err == nil {
					return expensesSaved(c, d, in.SpentOn)
				}
			}
			return expensesFormError(c, err, func(msg string) (templ.Component, error) {
				return expensesEditPage(c.UserContext(), d.DB, e, form, msg)
			})
		})

		app.Get("/expenses/:id/delete", func(c *fiber.Ctx) error {
			id, err := ParamID(c, "id")
			if err != nil {
				return err
			}
			e, err := expenses.Get(c.UserContext(), d.DB, id)
			if err != nil {
				return err
			}
			path := "/expenses/" + id.String()
			return Render(c, views.ExpensesConfirm("/expenses", "Delete expense",
				"Delete the "+money.Format(e.AmountCents)+" expense from "+e.SpentOn.String()+" and its receipts? This can't be undone.",
				path+"/delete", path))
		})

		app.Post("/expenses/:id/delete", func(c *fiber.Ctx) error {
			id, err := ParamID(c, "id")
			if err != nil {
				return err
			}
			if err := expenses.Delete(c.UserContext(), d.DB, id); err != nil {
				return err
			}
			return c.Redirect("/expenses", fiber.StatusSeeOther)
		})

		app.Post("/expenses/:id/receipts", func(c *fiber.Ctx) error {
			id, err := ParamID(c, "id")
			if err != nil {
				return err
			}
			e, err := expenses.Get(c.UserContext(), d.DB, id)
			if err != nil {
				return err
			}
			if err = expensesUpload(c, d.DB, id); err == nil {
				return c.Redirect("/expenses/"+id.String(), fiber.StatusSeeOther)
			}
			return expensesFormError(c, err, func(msg string) (templ.Component, error) {
				return expensesEditPage(c.UserContext(), d.DB, e, expensesFormOf(e), msg)
			})
		})

		app.Get("/expenses/:id/receipts/:receipt", func(c *fiber.Ctx) error {
			id, receiptID, err := expensesReceiptIDs(c)
			if err != nil {
				return err
			}
			r, err := expenses.GetReceipt(c.UserContext(), d.DB, id, receiptID)
			if err != nil {
				return err
			}
			// Always a download: an upload must never render in this origin.
			c.Set(fiber.HeaderContentType, expenses.ServedType(r.ContentType))
			c.Set(fiber.HeaderContentDisposition,
				`attachment; filename="`+expenses.SafeFilename(r.Filename, r.ContentType)+`"`)
			c.Set(fiber.HeaderXContentTypeOptions, "nosniff")
			return c.Send(r.Data)
		})

		app.Get("/expenses/:id/receipts/:receipt/delete", func(c *fiber.Ctx) error {
			id, receiptID, err := expensesReceiptIDs(c)
			if err != nil {
				return err
			}
			receipts, err := expenses.Receipts(c.UserContext(), d.DB, id)
			if err != nil {
				return err
			}
			for _, r := range receipts {
				if r.ID == receiptID {
					back := "/expenses/" + id.String()
					return Render(c, views.ExpensesConfirm("/expenses", "Delete receipt",
						"Delete "+r.Filename+"? This can't be undone.", back+"/receipts/"+r.ID.String()+"/delete", back))
				}
			}
			return apperr.ErrNotFound
		})

		app.Post("/expenses/:id/receipts/:receipt/delete", func(c *fiber.Ctx) error {
			id, receiptID, err := expensesReceiptIDs(c)
			if err != nil {
				return err
			}
			if err := expenses.DeleteReceipt(c.UserContext(), d.DB, id, receiptID); err != nil {
				return err
			}
			return c.Redirect("/expenses/"+id.String(), fiber.StatusSeeOther)
		})
	})
}

func expensesList(c *fiber.Ctx, d Deps) error {
	ctx := c.UserContext()
	today, err := expensesToday(ctx, d)
	if err != nil {
		return err
	}
	year := today.Time().Year()
	v := views.ExpenseList{
		From:       c.Query("from", dates.New(year, 1, 1).String()),
		To:         c.Query("to", dates.New(year, 12, 31).String()),
		CategoryID: c.Query("category"),
		VendorID:   c.Query("vendor"),
		ClientID:   c.Query("client"),
	}
	filter := expenses.Filter{Page: c.QueryInt("page", 1)}
	for _, f := range []struct {
		dst *uuid.UUID
		raw string
	}{{&filter.CategoryID, v.CategoryID}, {&filter.VendorID, v.VendorID}, {&filter.ClientID, v.ClientID}} {
		if *f.dst, err = expensesID(f.raw); err != nil {
			return err
		}
	}
	// A bad date stays zero, which List rejects with a message.
	filter.From, _ = dates.Parse(v.From)
	filter.To, _ = dates.Parse(v.To)

	v.Page, err = expenses.List(ctx, d.DB, filter)
	if msg, ok := apperr.Message(err); ok {
		c.Status(fiber.StatusUnprocessableEntity)
		v.Error = msg
	} else if err != nil {
		return err
	}
	if v.Owed, err = expenses.OwedByPerson(ctx, d.DB); err != nil {
		return err
	}
	query := url.Values{"from": {v.From}, "to": {v.To}, "category": {v.CategoryID}, "vendor": {v.VendorID}, "client": {v.ClientID}}
	v.PrevURL, v.NextURL = expensesPageURLs("/expenses", query, v.Page.Page, v.Page.Pages)

	choices, err := expensesChoices(ctx, d.DB, v.ClientID)
	if err != nil {
		return err
	}
	// Archived clients still have past expenses to filter by.
	if choices.Clients, err = expensesClients(ctx, d.DB, v.ClientID, true); err != nil {
		return err
	}
	return Render(c, views.ExpensesList(v, choices))
}

// expensesPayers lists who can be named as having paid: the members, and the
// person the expense already names. It is empty, which hides the fields, for a
// business of one with nobody named.
func expensesPayers(ctx context.Context, db *sql.DB, current uuid.UUID, name string) ([]views.ExpenseOption, error) {
	members, err := expenses.Payers(ctx, db)
	if err != nil {
		return nil, err
	}
	if len(members) < 2 && current == uuid.Nil {
		return nil, nil
	}
	var out []views.ExpenseOption
	listed := current == uuid.Nil
	for _, m := range members {
		listed = listed || m.ID == current
		out = append(out, views.ExpenseOption{Value: m.ID.String(), Label: m.Name})
	}
	if !listed {
		out = append(out, views.ExpenseOption{Value: current.String(), Label: name})
	}
	return out, nil
}

// onlyOption preselects a required picker that offers a single choice.
func onlyOption(options []views.ExpenseOption) string {
	if len(options) != 1 {
		return ""
	}
	return options[0].Value
}

// expensesSaved returns to the list showing day: the list opens on this year.
func expensesSaved(c *fiber.Ctx, d Deps, day dates.Date) error {
	today, err := expensesToday(c.UserContext(), d)
	if err != nil {
		return err
	}
	year := day.Time().Year()
	if year == today.Time().Year() {
		return c.Redirect("/expenses", fiber.StatusSeeOther)
	}
	return c.Redirect("/expenses?"+url.Values{
		"from": {dates.New(year, 1, 1).String()},
		"to":   {dates.New(year, 12, 31).String()},
	}.Encode(), fiber.StatusSeeOther)
}

func expensesPageURLs(path string, query url.Values, page, pages int) (prev, next string) {
	link := func(n int) string {
		query.Set("page", strconv.Itoa(n))
		return path + "?" + query.Encode()
	}
	if page > 1 {
		prev = link(min(page-1, pages))
	}
	if page < pages {
		next = link(page + 1)
	}
	return prev, next
}

func expensesToday(ctx context.Context, d Deps) (dates.Date, error) {
	loc, err := d.Settings.Location(ctx)
	if err != nil {
		return dates.Date{}, err
	}
	return dates.Today(d.Now(), loc), nil
}

// expensesClients lists clients for a picker: active ones and the selected one,
// or all of them.
func expensesClients(ctx context.Context, db *sql.DB, selected string, all bool) ([]views.ExpenseOption, error) {
	list, err := clients.List(ctx, db, true)
	if err != nil {
		return nil, err
	}
	var out []views.ExpenseOption
	for _, cl := range list {
		if all || cl.ArchivedAt == nil || cl.ID.String() == selected {
			out = append(out, views.ExpenseOption{Value: cl.ID.String(), Label: cl.Name})
		}
	}
	return out, nil
}

func expensesChoices(ctx context.Context, db *sql.DB, clientID string) (views.ExpenseChoices, error) {
	var out views.ExpenseChoices
	categories, err := expenses.Categories(ctx, db)
	if err != nil {
		return out, err
	}
	for _, cat := range categories {
		out.Categories = append(out.Categories, views.ExpenseOption{Value: cat.ID.String(), Label: cat.Name})
	}
	vendors, err := expenses.Vendors(ctx, db)
	if err != nil {
		return out, err
	}
	for _, v := range vendors {
		out.Vendors = append(out.Vendors, views.ExpenseOption{Value: v.ID.String(), Label: v.Name})
	}
	out.Clients, err = expensesClients(ctx, db, clientID, false)
	return out, err
}

// expensesFormError re-renders a form for bad input and passes other errors on.
func expensesFormError(c *fiber.Ctx, err error, page func(msg string) (templ.Component, error)) error {
	msg, ok := apperr.Message(err)
	if !ok {
		return err
	}
	view, err := page(msg)
	if err != nil {
		return err
	}
	c.Status(fiber.StatusUnprocessableEntity)
	return Render(c, view)
}

// expensesID reads an optional id from a form or query. A malformed one is a 404.
func expensesID(raw string) (uuid.UUID, error) {
	if raw == "" {
		return uuid.Nil, nil
	}
	id, err := uuid.Parse(raw)
	if err != nil {
		return uuid.Nil, apperr.ErrNotFound
	}
	return id, nil
}

// expensesDate reads a date field; "" is no date.
func expensesDate(raw string) (dates.Date, error) {
	if raw == "" {
		return dates.Date{}, nil
	}
	d, err := dates.Parse(raw)
	if err != nil {
		return dates.Date{}, apperr.Invalid("Enter dates as YYYY-MM-DD.")
	}
	return d, nil
}

// expensesAmounts parses the amount and the optional tax.
func expensesAmounts(amount, tax string) (amountCents, taxCents int64, err error) {
	if amountCents, err = money.Parse(amount); err != nil {
		return 0, 0, apperr.Invalid("Enter an amount such as 12.50.")
	}
	if strings.TrimSpace(tax) != "" {
		if taxCents, err = money.Parse(tax); err != nil {
			return 0, 0, apperr.Invalid("Enter the tax as an amount such as 1.25, or leave it empty.")
		}
	}
	return amountCents, taxCents, nil
}

func expensesReadForm(c *fiber.Ctx) views.ExpenseForm {
	return views.ExpenseForm{
		Date: c.FormValue("date"), Vendor: c.FormValue("vendor"), CategoryID: c.FormValue("category"),
		ClientID: c.FormValue("client"), PaidBy: c.FormValue("paid_by"), PaidBackOn: c.FormValue("paid_back_on"), Amount: c.FormValue("amount"), Tax: c.FormValue("tax"), Note: c.FormValue("note"),
	}
}

func expensesFormOf(e expenses.Expense) views.ExpenseForm {
	paidBack := ""
	if !e.PaidBackOn.IsZero() {
		paidBack = e.PaidBackOn.String()
	}
	return views.ExpenseForm{
		PaidBy: expensesIDString(e.PaidBy), PaidBackOn: paidBack,
		Date: e.SpentOn.String(), Vendor: e.Vendor, CategoryID: expensesIDString(e.CategoryID),
		ClientID: expensesIDString(e.ClientID), Amount: money.Format(e.AmountCents),
		Tax: money.Format(e.TaxCents), Note: e.Note,
	}
}

func expensesIDString(id uuid.UUID) string {
	if id == uuid.Nil {
		return ""
	}
	return id.String()
}

func expensesInput(f views.ExpenseForm) (in expenses.Input, err error) {
	in.Vendor, in.Note = f.Vendor, f.Note
	if in.CategoryID, err = expensesID(f.CategoryID); err != nil {
		return in, err
	}
	if in.ClientID, err = expensesID(f.ClientID); err != nil {
		return in, err
	}
	if in.SpentOn, err = expensesDate(f.Date); err != nil {
		return in, err
	}
	if in.PaidBy, err = expensesID(f.PaidBy); err != nil {
		return in, err
	}
	if in.PaidBackOn, err = expensesDate(f.PaidBackOn); err != nil {
		return in, err
	}
	in.AmountCents, in.TaxCents, err = expensesAmounts(f.Amount, f.Tax)
	return in, err
}

func expensesEditPage(ctx context.Context, db *sql.DB, e expenses.Expense, f views.ExpenseForm, msg string) (templ.Component, error) {
	choices, err := expensesChoices(ctx, db, f.ClientID)
	if err != nil {
		return nil, err
	}
	if choices.Payers, err = expensesPayers(ctx, db, e.PaidBy, e.PaidByName); err != nil {
		return nil, err
	}
	receipts, err := expenses.Receipts(ctx, db, e.ID)
	if err != nil {
		return nil, err
	}
	return views.ExpensesEdit(e, f, choices, receipts, msg), nil
}

func expensesUpload(c *fiber.Ctx, db *sql.DB, id uuid.UUID) error {
	header, err := c.FormFile("receipt")
	if err != nil {
		return apperr.Invalid("Choose a file to upload.")
	}
	file, err := header.Open()
	if err != nil {
		return err
	}
	defer file.Close()
	// One byte over the limit is enough for AddReceipt to refuse it.
	data, err := io.ReadAll(io.LimitReader(file, expenses.MaxReceiptBytes+1))
	if err != nil {
		return err
	}
	_, err = expenses.AddReceipt(c.UserContext(), db, expenses.ReceiptInput{ExpenseID: id, Filename: header.Filename, Data: data})
	return err
}

func expensesReceiptIDs(c *fiber.Ctx) (expense, receipt uuid.UUID, err error) {
	if expense, err = ParamID(c, "id"); err != nil {
		return
	}
	receipt, err = ParamID(c, "receipt")
	return
}
