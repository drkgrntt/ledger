package server_test

import (
	"net/url"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestInvoicePages(t *testing.T) {
	app, d := newApp(t)
	seedInTestOrg(t, d)
	seedInTestOrg(t, d)
	res, _ := do(t, app, "POST", "/login", opts{form: addUser(t, d)})
	cookie := cookieFrom(res).Value

	var client uuid.UUID
	if err := d.DB.QueryRow(`INSERT INTO clients (name, default_rate_cents) VALUES ('Acme', 10000) RETURNING id`).Scan(&client); err != nil {
		t.Fatal(err)
	}

	get := func(path string, status int, contains ...string) string {
		t.Helper()
		res, body := do(t, app, "GET", path, opts{cookie: cookie})
		if res.StatusCode != status {
			t.Fatalf("GET %s: %d %s", path, res.StatusCode, body)
		}
		for _, c := range contains {
			if !strings.Contains(body, c) {
				t.Errorf("GET %s: missing %q", path, c)
			}
		}
		return body
	}
	post := func(path string, form url.Values, status int, contains string) string {
		t.Helper()
		if form == nil {
			form = url.Values{}
		}
		res, body := do(t, app, "POST", path, opts{cookie: cookie, form: form})
		if res.StatusCode != status || !strings.Contains(body, contains) {
			t.Fatalf("POST %s: %d %s", path, res.StatusCode, body)
		}
		return res.Header.Get("Location")
	}

	get("/invoices/new", 200, "Acme", `name="line_unit"`)
	form := url.Values{
		"client_id": {client.String()}, "notes": {"first\r\nsecond"},
		"line_id": {"", ""}, "line_description": {"Work", ""}, "line_quantity": {"2", ""},
		"line_unit": {"1,000.00", ""}, "line_tax_name": {"", ""}, "line_tax_rate": {"", ""},
	}
	bad := url.Values{}
	for k, v := range form {
		bad[k] = v
	}
	bad["line_unit"] = []string{"abc", ""}
	post("/invoices", bad, 422, "Line 1: enter a unit price")
	path := post("/invoices", form, 303, "")

	get(path, 200, "Work", "2,000.00", "Mark as sent", "first\nsecond</p>")
	// Textareas must not gain whitespace on each save.
	get(path+"/edit", 200, ">first\nsecond</textarea>", ">Work</textarea>", `value="1,000.00"`)
	post(path, bad, 422, "Line 1")
	post(path, url.Values{"client_id": {client.String()}}, 422, "issue and due dates")

	res, body := do(t, app, "GET", path+"/pdf", opts{cookie: cookie})
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "application/pdf" ||
		res.Header.Get("Content-Disposition") != `attachment; filename="invoice-0000001.pdf"` ||
		!strings.HasPrefix(body, "%PDF-") {
		t.Errorf("pdf: %d %v", res.StatusCode, res.Header)
	}

	post(path+"/time", url.Values{"from": {"2026-01-01"}, "to": {"2026-01-31"}}, 422, "no unbilled time")
	post(path+"/payments", url.Values{"amount": {"1"}, "paid_on": {"2026-01-02"}}, 422, "sent invoices")
	post(path+"/send", nil, 303, "")
	post(path+"/send", nil, 422, "Only drafts")
	post(path+"/delete", nil, 422, "Only drafts")
	if res, _ := do(t, app, "GET", path+"/edit", opts{cookie: cookie}); res.StatusCode != 303 {
		t.Errorf("edit sent: %d", res.StatusCode)
	}
	post(path+"/payments", url.Values{"amount": {"x"}, "paid_on": {"2026-01-02"}, "method": {"Check"}}, 422, `value="Check"`)
	post(path+"/payments", url.Values{"amount": {"5,000"}, "paid_on": {"2026-01-02"}}, 422, "more than the balance")
	post(path+"/payments", url.Values{"amount": {"500.00"}, "paid_on": {"2026-01-02"}}, 303, "")
	page := get(path, 200, "1,500.00", "Record payment")
	post(path+"/void", nil, 422, "Delete the payments")

	start := strings.Index(page, path+"/payments/")
	end := strings.Index(page[start:], `/delete"`)
	post(page[start:start+end]+"/delete", nil, 303, "")
	post(path+"/void", nil, 303, "")

	get("/invoices?status=void&client_id="+client.String()+"&page=x", 200, "0000001")
	get("/invoices?status=zzz", 422)
	get("/invoices?client_id=zzz", 404)

	if err := func() error {
		_, err := d.DB.Exec(`INSERT INTO time_entries (client_id, work_date, duration_seconds) VALUES ($1, '2026-01-05', 3600)`, client)
		return err
	}(); err != nil {
		t.Fatal(err)
	}
	get("/invoices/from-time", 200, "Create draft")
	rng := url.Values{"client_id": {client.String()}, "from": {"2026-01-01"}, "to": {"nope"}}
	post("/invoices/from-time", rng, 422, "YYYY-MM-DD")
	rng.Set("to", "2026-01-31")
	draft := post("/invoices/from-time", rng, 303, "")
	get(draft, 200, "Time (2026-01-01 to 2026-01-31)")
	post(draft+"/delete", nil, 303, "")

	unknown := "/invoices/" + uuid.NewString()
	for _, p := range []string{unknown, unknown + "/edit", unknown + "/pdf", "/invoices/zzz"} {
		get(p, 404)
	}
	for _, p := range []string{unknown, unknown + "/send", unknown + "/void", unknown + "/delete",
		path + "/payments/zzz/delete", path + "/payments/" + uuid.NewString() + "/delete"} {
		post(p, nil, 404, "")
	}
	post("/invoices", url.Values{"client_id": {uuid.NewString()}}, 404, "")

	get("/settings/business", 200, "Next invoice number")
	settings := url.Values{
		"name": {"My Co"}, "address": {"1 Road\r\nTown"}, "timezone": {"Europe/London"},
		"next_invoice_number": {"3"}, "next_invoice_number_was": {"3"},
	}
	post("/settings/business", settings, 303, "")
	get("/settings/business?saved=1", 200, "My Co", ">1 Road\nTown</textarea>", "Saved.", `value="3"`)
	settings.Set("next_invoice_number", "1")
	post("/settings/business", settings, 422, "cannot go backwards")
	settings.Set("next_invoice_number", "x")
	post("/settings/business", settings, 422, "whole number")
	// A stale but untouched number is not written back.
	settings.Set("next_invoice_number", "1")
	settings.Set("next_invoice_number_was", "1")
	post("/settings/business", settings, 303, "")
	get("/settings/business", 200, `value="3"`)
}
