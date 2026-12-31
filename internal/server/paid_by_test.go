package server_test

import (
	"net/url"
	"strings"
	"testing"

	"ledger/internal/auth"
)

// "Paid by" stays out of the way until an org has a second person.
func TestPaidByOnExpenses(t *testing.T) {
	app, d := newApp(t)
	res, _ := do(t, app, "POST", "/login", opts{form: addUser(t, d)})
	web := webClient{t, app, cookieFrom(res).Value}
	org := ensureOrg(t, d)
	var category string
	if err := d.DB.QueryRow(`INSERT INTO categories (org_id, name) VALUES ($1, 'Software') RETURNING id`, org).Scan(&category); err != nil {
		t.Fatal(err)
	}
	if body := web.get("/expenses/new"); strings.Contains(body, "Paid by") {
		t.Error("solo org: the form asks who paid")
	}

	sam := addMember(t, d, org, "sam@example.com", auth.RoleMember)
	web.get("/expenses/new", "Paid by", ">The business<", ">sam<", "Paid back on")

	res, _ = do(t, app, "POST", "/expenses", opts{cookie: web.cookie, form: url.Values{"date": {"2026-03-05"},
		"vendor": {"Host Co"}, "category": {category}, "amount": {"12.50"}, "paid_by": {sam.String()}}})
	if res.StatusCode != 303 {
		t.Fatalf("create: %d", res.StatusCode)
	}
	page := res.Header.Get("Location")
	id := strings.TrimPrefix(page, "/expenses/")
	web.get("/expenses?from=2020-01-01&to=2020-12-31", "Owed to sam", "12.50")
	web.get(page, `value="`+sam.String()+`" selected`)

	s, err := connect(t, listen(t, app), newToken(t, d, true))
	if err != nil {
		t.Fatal(err)
	}
	got := must(t, s, "update_expense", map[string]any{"expense_id": id, "note": "domain"})
	if got["paid_by"] != "sam" {
		t.Errorf("an MCP edit lost the payer: %v", got)
	}
	web.get("/settings/export/tables/expenses", ",paid_by_user_id,paid_back_on\n", sam.String())

	res, _ = do(t, app, "POST", page, opts{cookie: web.cookie, form: url.Values{"date": {"2026-03-05"}, "vendor": {"Host Co"},
		"category": {category}, "amount": {"12.50"}, "paid_by": {sam.String()}, "paid_back_on": {"2026-03-20"}}})
	if res.StatusCode != 303 {
		t.Fatalf("pay back: %d", res.StatusCode)
	}
	if body := web.get("/expenses"); strings.Contains(body, "Owed to") {
		t.Error("still owed after being paid back")
	}
	web.get(page, "2026-03-20")
}
