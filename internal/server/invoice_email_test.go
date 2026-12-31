package server_test

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"

	"ledger/internal/mail"
	"ledger/internal/server"
)

type stubSender struct {
	n    int
	err  error
	last mail.Message
}

func (s *stubSender) Send(_ context.Context, m mail.Message) error {
	s.n++
	s.last = m
	return s.err
}

func TestInvoiceEmailPages(t *testing.T) {
	_, d := newApp(t)
	seedInTestOrg(t, d)
	sender := &stubSender{}
	d.Mail = sender
	app, err := server.New(d, base)
	if err != nil {
		t.Fatal(err)
	}
	d.Mail = nil
	unconfigured, err := server.New(d, base)
	if err != nil {
		t.Fatal(err)
	}
	res, _ := do(t, app, "POST", "/login", opts{form: addUser(t, d)})
	cookie := cookieFrom(res).Value

	var id string
	if err := d.DB.QueryRow(`
		WITH c AS (INSERT INTO clients (name, email) VALUES ('Acme', 'ap@acme.example') RETURNING id),
		i AS (INSERT INTO invoices (client_id, number, issued_on, due_on, total_cents)
			SELECT id, '0000001', '2026-01-01', '2026-01-31', 100 FROM c RETURNING id)
		INSERT INTO invoice_lines (invoice_id, description, quantity, unit_cents, amount_cents, position)
		SELECT id, 'Work', 1, 100, 100, 0 FROM i RETURNING invoice_id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(`UPDATE business_settings SET email = 'me@biz.example'`); err != nil {
		t.Fatal(err)
	}
	path := "/invoices/" + id

	expect := func(method, p string, form url.Values, status int, contains ...string) {
		t.Helper()
		res, body := do(t, app, method, p, opts{cookie: cookie, form: form})
		check(t, method+" "+p, res.StatusCode, status, body, contains...)
	}
	expect("GET", path, nil, 200, path+"/email", "Mark as sent")
	expect("GET", path+"/email", nil, 200, `value="ap@acme.example"`, "Invoice 0000001", "Replies go to me@biz.example")

	res, body := do(t, unconfigured, "GET", path+"/email", opts{cookie: cookie})
	check(t, "unconfigured form", res.StatusCode, 200, body, "not configured")
	form := url.Values{"to": {"other@acme.example"}, "subject": {"Hi"}, "message": {"Body text"}}
	res, body = do(t, unconfigured, "POST", path+"/email", opts{cookie: cookie, form: form})
	check(t, "unconfigured send", res.StatusCode, 422, body, "not configured")

	sender.err = errors.New("boom secret detail")
	res, body = do(t, app, "POST", path+"/email", opts{cookie: cookie, form: form})
	check(t, "failed send", res.StatusCode, 422, body, "could not be sent", `value="other@acme.example"`, ">Body text<")
	sender.err = nil
	expect("GET", path, nil, 200, "Mark as sent")
	expect("POST", path+"/email", form, 303)
	if sender.n != 2 {
		t.Errorf("sends: %d", sender.n)
	}
	expect("GET", path+"?emailed=1", nil, 200, "Email sent.")

	// The sender's name is the business profile's, and follows it.
	if _, err := d.DB.Exec(`UPDATE business_settings SET name = 'Me and Jake LLC'`); err != nil {
		t.Fatal(err)
	}
	expect("POST", path+"/email", form, 303)
	if sender.last.FromName != "Me and Jake LLC" || sender.last.ReplyTo != "me@biz.example" {
		t.Errorf("from name %q, reply to %q", sender.last.FromName, sender.last.ReplyTo)
	}
	expect("GET", "/invoices/zzz/email", nil, 404)
	expect("POST", "/invoices/00000000-0000-0000-0000-000000000000/email", form, 404)
	for _, m := range []string{"GET", "POST"} {
		res, _ := do(t, app, m, path+"/email", opts{form: form})
		if res.StatusCode == 200 || sender.n != 3 {
			t.Errorf("%s without a session: %d", m, res.StatusCode)
		}
	}
}

func check(t *testing.T, name string, got, want int, body string, contains ...string) {
	t.Helper()
	if got != want {
		t.Fatalf("%s: %d %s", name, got, body)
	}
	for _, c := range contains {
		if !strings.Contains(body, c) {
			t.Errorf("%s: missing %q", name, c)
		}
	}
}
