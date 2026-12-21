package server_test

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"

	"ledger/internal/expenses"
	"ledger/internal/server/middleware"
)

func expensesUploadReq(t *testing.T, app *fiber.App, path, cookie, filename string, data []byte) (*http.Response, string) {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	part, err := w.CreateFormFile("receipt", filename)
	if err != nil {
		t.Fatal(err)
	}
	part.Write(data)
	w.Close()
	req := httptest.NewRequest("POST", path, &buf)
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("Origin", base)
	req.AddCookie(&http.Cookie{Name: middleware.CookieName, Value: cookie})
	res, err := app.Test(req, -1)
	if err != nil {
		t.Fatal(err)
	}
	var body bytes.Buffer
	body.ReadFrom(res.Body)
	return res, body.String()
}

func TestExpensesAndMileageScreens(t *testing.T) {
	app, d := newApp(t)
	res, _ := do(t, app, "POST", "/login", opts{form: addUser(t, d)})
	cookie := cookieFrom(res).Value
	ctx := context.Background()

	get := func(path string, status int, contains ...string) string {
		t.Helper()
		res, body := do(t, app, "GET", path, opts{cookie: cookie})
		if res.StatusCode != status {
			t.Errorf("GET %s: %d, want %d", path, res.StatusCode, status)
		}
		for _, s := range contains {
			if !strings.Contains(body, s) {
				t.Errorf("GET %s: missing %q", path, s)
			}
		}
		return body
	}
	post := func(path string, form url.Values, status int, contains ...string) string {
		t.Helper()
		res, body := do(t, app, "POST", path, opts{cookie: cookie, form: form})
		if res.StatusCode != status {
			t.Errorf("POST %s: %d, want %d: %s", path, res.StatusCode, status, body)
		}
		for _, s := range contains {
			if !strings.Contains(body, s) {
				t.Errorf("POST %s: missing %q", path, s)
			}
		}
		return res.Header.Get("Location")
	}
	missing := uuid.NewString()

	// Categories.
	post("/settings/categories", url.Values{"name": {""}}, 422, "Enter a name.")
	post("/settings/categories", url.Values{"name": {"Software"}, "schedule_c_line": {"18"}}, 303)
	cats, err := expenses.Categories(ctx, d.DB)
	if err != nil || len(cats) != 1 {
		t.Fatal(cats, err)
	}
	cat := cats[0].ID.String()
	get("/settings/categories", 200, "Software")
	get("/settings/categories/"+cat, 200, `value="18"`)
	post("/settings/categories/"+cat, url.Values{"name": {"Tools"}}, 303)
	get("/settings/categories/"+cat+"/delete", 200, "Delete the category Tools?")
	get("/settings/categories/"+missing, 404)
	post("/settings/categories/nope", url.Values{"name": {"x"}}, 404)

	// Expenses.
	get("/expenses", 200, "No expenses match.")
	get("/expenses/new", 200, "Tools")
	form := url.Values{"date": {"2026-03-05"}, "vendor": {"<b>Acme</b>"}, "category": {cat}, "amount": {"1,234.50"}, "tax": {""}}
	bad := url.Values{"date": {"2026-03-05"}, "vendor": {"Kept vendor"}, "category": {cat}, "amount": {"1.234"}}
	post("/expenses", bad, 422, "Enter an amount", `value="Kept vendor"`, `value="1.234"`)
	location := post("/expenses", form, 303)
	id := strings.TrimPrefix(location, "/expenses/")
	body := get(location, 200, `value="1,234.50"`, "No receipts.")
	if strings.Contains(body, "<b>Acme") {
		t.Error("vendor not escaped")
	}
	// The default range is the current year, so name it: the clock is real.
	get("/expenses?from=2026-01-01&to=2026-12-31", 200, "1,234.50", "1 expenses")
	get("/expenses?from=bad&to=2026-12-31", 422, "Choose a start and end date.")
	get("/expenses?category=nope", 404)
	get("/expenses/"+missing, 404)
	get("/expenses/nope", 404)
	post("/expenses/"+missing, form, 404)
	post("/expenses/"+missing+"/delete", url.Values{}, 404)
	form.Set("amount", "-5")
	post(location, form, 303)
	form.Set("tax", "1")
	post(location, form, 422, "Tax must have the same sign")
	post("/settings/categories/"+cat+"/delete", url.Values{}, 422, "can&#39;t be deleted")

	// Receipts.
	res, body = expensesUploadReq(t, app, location+"/receipts", cookie, "page.pdf", []byte("<html></html>"))
	if res.StatusCode != 422 || !strings.Contains(body, "Receipts must be") {
		t.Errorf("html upload: %d", res.StatusCode)
	}
	res, body = expensesUploadReq(t, app, location+"/receipts", cookie, "big.pdf",
		append([]byte("%PDF-"), make([]byte, expenses.MaxReceiptBytes)...))
	if res.StatusCode != 422 || !strings.Contains(body, "at most 10 MB") {
		t.Errorf("big upload: %d", res.StatusCode)
	}
	if res, _ = expensesUploadReq(t, app, "/expenses/"+missing+"/receipts", cookie, "a.pdf", []byte("%PDF-")); res.StatusCode != 404 {
		t.Errorf("upload to missing expense: %d", res.StatusCode)
	}
	post(location+"/receipts", url.Values{}, 422, "Choose a file to upload.")
	if res, _ = expensesUploadReq(t, app, location+"/receipts", cookie, `my "scan".html`, []byte("%PDF-1.7 x")); res.StatusCode != 303 {
		t.Fatalf("upload: %d", res.StatusCode)
	}
	list, err := expenses.Receipts(ctx, d.DB, uuid.MustParse(id))
	if err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	receipt := location + "/receipts/" + list[0].ID.String()
	res, body = do(t, app, "GET", receipt, opts{cookie: cookie})
	if res.StatusCode != 200 || body != "%PDF-1.7 x" {
		t.Errorf("download: %d %q", res.StatusCode, body)
	}
	for header, want := range map[string]string{
		"Content-Type":           "application/pdf",
		"Content-Disposition":    `attachment; filename="my _scan_.pdf"`,
		"X-Content-Type-Options": "nosniff",
	} {
		if got := res.Header.Get(header); got != want {
			t.Errorf("%s = %q", header, got)
		}
	}
	if res, _ := do(t, app, "GET", receipt, opts{}); res.StatusCode != 303 {
		t.Errorf("signed-out download: %d", res.StatusCode)
	}
	get("/expenses/"+missing+"/receipts/"+list[0].ID.String(), 404)
	get(location+"/receipts/"+missing+"/delete", 404)
	get(receipt+"/delete", 200, "Delete my _scan_.pdf?")
	post(receipt+"/delete", url.Values{}, 303)
	get(receipt, 404)
	get(location+"/delete", 200, "can&#39;t be undone")
	get(location, 200) // the confirm page alone deletes nothing
	post(location+"/delete", url.Values{}, 303)
	get(location, 404)

	// Recurring.
	get("/recurring", 200, "No recurring expenses.")
	get("/recurring/new", 200, "A start date in the past")
	rec := url.Values{"vendor": {"Host"}, "category": {cat}, "amount": {"10"}, "frequency": {"monthly"}, "interval": {"x"}, "start": {"2026-01-31"}}
	post("/recurring", rec, 422, "whole number")
	rec.Set("interval", "2")
	post("/recurring", rec, 303)
	rules, err := expenses.Rules(ctx, d.DB)
	if err != nil || len(rules) != 1 {
		t.Fatal(rules, err)
	}
	rule := "/recurring/" + rules[0].ID.String()
	get("/recurring", 200, "Every 2 months", "2026-01-31")
	get(rule, 200, "Pause")
	post(rule+"/pause", url.Values{}, 303)
	get(rule, 200, "Resume", "Paused")
	post(rule+"/resume", url.Values{}, 303)
	post(rule, rec, 303)
	rec.Set("end", "2025-01-01")
	post(rule, rec, 422, "before the start date")
	get(rule+"/delete", 200, "are kept")
	post(rule+"/delete", url.Values{}, 303)
	get(rule, 404)
	post("/recurring/"+missing+"/pause", url.Values{}, 404)

	// Mileage.
	get("/mileage?year=2026", 200, "No trips this year.")
	get("/mileage", 200)
	get("/mileage?year=abc", 422, "Enter a year")
	get("/mileage/new", 200, "Miles")
	trip := url.Values{"date": {"2026-04-01"}, "miles": {"0"}, "purpose": {"Client visit"}}
	post("/mileage", trip, 422, "more than zero", `value="Client visit"`)
	trip.Set("miles", "12.5")
	if got := post("/mileage", trip, 303); got != "/mileage?year=2026" {
		t.Errorf("redirect: %s", got)
	}
	body = get("/mileage?year=2026", 200, "12.50 miles", "have no rate", "Client visit")

	post("/settings/mileage-rates", url.Values{"effective_from": {"2026-01-01"}, "cents_per_mile": {"0"}}, 422, "Enter cents per mile")
	post("/settings/mileage-rates", url.Values{"effective_from": {"soon"}, "cents_per_mile": {"1"}}, 422, "YYYY-MM-DD")
	rateForm := url.Values{"effective_from": {"2026-01-01"}, "cents_per_mile": {"100"}}
	post("/settings/mileage-rates", rateForm, 303)
	body = get("/mileage?year=2026", 200, "12.50</strong>")
	if strings.Contains(body, "have no rate") {
		t.Error("rated miles reported as unrated")
	}
	body = get("/settings/mileage-rates", 200, "100.000")
	start := strings.Index(body, `href="/settings/mileage-rates/`) + len(`href="`)
	ratePath := body[start : start+strings.Index(body[start:], `"`)]
	get(ratePath, 200, "2026-01-01")
	post(ratePath, rateForm, 303)
	get(ratePath+"/delete", 200)
	post(ratePath+"/delete", url.Values{}, 303)
	get(ratePath, 404)

	body = get("/mileage?year=2026", 200)
	start = strings.Index(body, `"Date"><a href="/mileage/`) + len(`"Date"><a href="`)
	tripPath := body[start : start+strings.Index(body[start:], `"`)]
	get(tripPath, 200, `value="12.50"`)
	post(tripPath, trip, 303)
	get(tripPath+"/delete", 200)
	post(tripPath+"/delete", url.Values{}, 303)
	get(tripPath, 404)
	post("/mileage/"+missing, trip, 404)
}
