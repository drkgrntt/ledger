package invoicing_test

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"ledger/internal/apperr"
	"ledger/internal/dates"
	"ledger/internal/invoicing"
	"ledger/internal/testutil"
)

var (
	// 03:00 UTC on the 16th is still the 15th in America/Chicago.
	now   = time.Date(2026, 6, 16, 3, 0, 0, 0, time.UTC)
	today = dates.New(2026, 6, 15)
)

func day(d int) dates.Date { return dates.New(2026, 6, d) }

func queryID(t *testing.T, db *sql.DB, q string, args ...any) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := db.QueryRow(q, args...).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func exec(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.Exec(q, args...); err != nil {
		t.Fatal(err)
	}
}

func count(t *testing.T, db *sql.DB, q string, args ...any) (n int) {
	t.Helper()
	if err := db.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func newClient(t *testing.T, db *sql.DB) uuid.UUID {
	return queryID(t, db, `INSERT INTO clients (name, default_rate_cents) VALUES ('Acme', 10000) RETURNING id`)
}

func line(desc, qty string, unit int64) invoicing.LineInput {
	return invoicing.LineInput{Description: desc, Quantity: qty, UnitCents: unit}
}

func create(t *testing.T, db *sql.DB, client uuid.UUID, lines ...invoicing.LineInput) uuid.UUID {
	t.Helper()
	ctx := testutil.ContextOf(t, db)
	id, err := invoicing.Create(ctx, db, now, invoicing.Input{ClientID: client, Lines: lines})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func get(t *testing.T, db *sql.DB, id uuid.UUID) invoicing.Invoice {
	t.Helper()
	ctx := testutil.ContextOf(t, db)
	v, err := invoicing.Get(ctx, db, id)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func inputOf(v invoicing.Invoice) invoicing.Input {
	in := invoicing.Input{ClientID: v.ClientID, IssuedOn: v.IssuedOn, DueOn: v.DueOn, Notes: v.Notes}
	for _, l := range v.Lines {
		in.Lines = append(in.Lines, invoicing.LineInput{ID: l.ID, Description: l.Description,
			Quantity: l.Quantity, UnitCents: l.UnitCents, TaxName: l.TaxName, TaxRate: l.TaxRate})
	}
	return in
}

func wantInvalid(t *testing.T, err error, part string) {
	t.Helper()
	if msg, ok := apperr.Message(err); !ok || !strings.Contains(msg, part) {
		t.Errorf("want invalid containing %q, got %v", part, err)
	}
}

func wantNotFound(t *testing.T, err error) {
	t.Helper()
	if !errors.Is(err, apperr.ErrNotFound) {
		t.Errorf("want not found, got %v", err)
	}
}

func TestCreateDefaultsAndRounding(t *testing.T) {
	db := testutil.NewDB(t)
	testutil.OrgContext(t, db)
	client := newClient(t, db)
	// Each line rounds half up on its own: 0.5 cent twice is 2, not 1.
	a := invoicing.LineInput{Description: "a", Quantity: "0.5", UnitCents: 1, TaxName: "VAT", TaxRate: "50"}
	v := get(t, db, create(t, db, client, a, a, line("c", "", 1000)))
	if v.SubtotalCents != 1002 || v.TaxCents != 2 || v.TotalCents != 1004 {
		t.Errorf("totals %d %d %d", v.SubtotalCents, v.TaxCents, v.TotalCents)
	}
	if v.IssuedOn != today || v.DueOn != today.AddDays(30) || v.Status != "draft" || v.Number != "0000001" {
		t.Errorf("defaults %+v", v)
	}
	if v.Lines[2].Quantity != "1.0000" || v.ClientName != "Acme" {
		t.Errorf("lines %+v", v.Lines)
	}
}

func TestCreateValidation(t *testing.T) {
	db := testutil.NewDB(t)
	ctx := testutil.OrgContext(t, db)
	client := newClient(t, db)
	ok := line("x", "1", 100)
	cases := map[string]struct {
		in   invoicing.Input
		want string
	}{
		"no client":   {invoicing.Input{}, "client"},
		"due early":   {invoicing.Input{ClientID: client, IssuedOn: day(10), DueOn: day(9)}, "due date"},
		"long notes":  {invoicing.Input{ClientID: client, Notes: strings.Repeat("n", 2001)}, "Notes"},
		"negative":    {invoicing.Input{ClientID: client, Lines: []invoicing.LineInput{line("x", "1", -1)}}, "negative"},
		"many lines":  {invoicing.Input{ClientID: client, Lines: make([]invoicing.LineInput, 201)}, "200"},
		"description": {invoicing.Input{ClientID: client, Lines: []invoicing.LineInput{line(" ", "1", 1)}}, "description"},
	}
	for _, q := range []string{"0", "-1", "1.00001", "abc", "1e3", "100000000"} {
		cases["qty "+q] = struct {
			in   invoicing.Input
			want string
		}{invoicing.Input{ClientID: client, Lines: []invoicing.LineInput{line("x", q, 1)}}, "quantity"}
	}
	for _, r := range []string{"-1", "101", "1.00001", "x"} {
		l := ok
		l.TaxRate = r
		cases["tax "+r] = struct {
			in   invoicing.Input
			want string
		}{invoicing.Input{ClientID: client, Lines: []invoicing.LineInput{l}}, "tax percent"}
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := invoicing.Create(ctx, db, now, c.in)
			wantInvalid(t, err, c.want)
		})
	}
	_, err := invoicing.Create(ctx, db, now, invoicing.Input{ClientID: uuid.New()})
	wantNotFound(t, err)
	l := ok
	l.ID = uuid.New()
	_, err = invoicing.Create(ctx, db, now, invoicing.Input{ClientID: client, Lines: []invoicing.LineInput{l}})
	wantNotFound(t, err)
	// Nothing was written and no number was used up.
	if n := count(t, db, `SELECT count(*) FROM invoices`); n != 0 {
		t.Errorf("%d invoices", n)
	}
	if v := get(t, db, create(t, db, client)); v.Number != "0000001" {
		t.Errorf("number %s", v.Number)
	}
}

func TestNumbers(t *testing.T) {
	db := testutil.NewDB(t)
	ctx := testutil.OrgContext(t, db)
	client := newClient(t, db)
	exec(t, db, `INSERT INTO invoices (client_id, number, issued_on, due_on, source, external_id)
		VALUES ($1, '0000002', now(), now(), 'freshbooks', '1')`, client)
	first := create(t, db, client)
	if err := invoicing.Delete(ctx, db, first); err != nil {
		t.Fatal(err)
	}
	// 1 was deleted and 2 is imported.
	if v := get(t, db, create(t, db, client)); v.Number != "0000003" {
		t.Errorf("number %s", v.Number)
	}

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := invoicing.Create(ctx, db, now, invoicing.Input{ClientID: client}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if n := count(t, db, `SELECT count(*) FROM invoices WHERE number BETWEEN '0000004' AND '0000011'`); n != 8 {
		t.Errorf("%d numbered in order", n)
	}
}

func addTime(t *testing.T, db *sql.DB, client uuid.UUID, project any, d dates.Date, seconds int) uuid.UUID {
	return queryID(t, db, `INSERT INTO time_entries (client_id, project_id, work_date, duration_seconds)
		VALUES ($1, $2, $3, $4) RETURNING id`, client, project, d, seconds)
}

const linked = `SELECT count(*) FROM time_entries WHERE invoice_line_id IS NOT NULL`

func TestCreateFromUnbilledTime(t *testing.T) {
	db := testutil.NewDB(t)
	ctx := testutil.OrgContext(t, db)
	client := newClient(t, db)
	own := queryID(t, db, `INSERT INTO projects (client_id, name, rate_cents) VALUES ($1, 'Build', 20000) RETURNING id`, client)
	inherit := queryID(t, db, `INSERT INTO projects (client_id, name) VALUES ($1, 'Care') RETURNING id`, client)

	// 18s + 18s is 0.01h: hours are summed before rounding.
	addTime(t, db, client, own, day(1), 3600+18)
	addTime(t, db, client, own, day(30), 18)
	addTime(t, db, client, inherit, day(2), 1800)
	addTime(t, db, client, nil, day(3), 5400)
	// None of these may be billed.
	addTime(t, db, client, own, dates.New(2026, 5, 31), 3600)
	addTime(t, db, client, own, dates.New(2026, 7, 1), 3600)
	exec(t, db, `UPDATE time_entries SET billable = false WHERE id = $1`, addTime(t, db, client, own, day(4), 3600))
	exec(t, db, `UPDATE time_entries SET started_at = now() WHERE id = $1`, addTime(t, db, client, own, day(4), 3600))
	addTime(t, db, newClient(t, db), nil, day(4), 3600)
	tiny := queryID(t, db, `INSERT INTO projects (client_id, name) VALUES ($1, 'Tiny') RETURNING id`, client)
	addTime(t, db, client, tiny, day(4), 17)

	id, err := invoicing.CreateFromUnbilledTime(ctx, db, client, day(1), day(30), invoicing.DraftOptions{Now: now})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	v := get(t, db, id)
	for _, l := range v.Lines {
		got = append(got, fmt.Sprintf("%s|%s|%d|%d", l.Description, l.Quantity, l.UnitCents, l.AmountCents))
	}
	want := []string{
		"Time (2026-06-01 to 2026-06-30)|1.5000|10000|15000",
		"Build (2026-06-01 to 2026-06-30)|1.0100|20000|20200",
		"Care (2026-06-01 to 2026-06-30)|0.5000|10000|5000",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") || v.TotalCents != 40200 {
		t.Errorf("lines %q total %d", got, v.TotalCents)
	}
	if n := count(t, db, linked); n != 4 {
		t.Errorf("%d linked", n)
	}

	// Nothing left: an error, not an empty invoice.
	_, err = invoicing.CreateFromUnbilledTime(ctx, db, client, day(1), day(30), invoicing.DraftOptions{Now: now})
	wantInvalid(t, err, "no unbilled time")
	if n := count(t, db, `SELECT count(*) FROM invoices`); n != 1 {
		t.Errorf("%d invoices", n)
	}
	_, err = invoicing.CreateFromUnbilledTime(ctx, db, client, day(30), day(1), invoicing.DraftOptions{Now: now})
	wantInvalid(t, err, "range")
	_, err = invoicing.CreateFromUnbilledTime(ctx, db, client, dates.Date{}, day(1), invoicing.DraftOptions{Now: now})
	wantInvalid(t, err, "dates")
	_, err = invoicing.CreateFromUnbilledTime(ctx, db, uuid.New(), day(1), day(30), invoicing.DraftOptions{Now: now})
	wantNotFound(t, err)

	// Adding to a draft appends and keeps earlier links.
	addTime(t, db, client, own, day(5), 3600)
	if err := invoicing.AddUnbilledTime(ctx, db, id, day(1), day(30)); err != nil {
		t.Fatal(err)
	}
	v = get(t, db, id)
	if len(v.Lines) != 4 || v.TotalCents != 60200 || count(t, db, linked) != 5 {
		t.Errorf("after add: %d lines, %d", len(v.Lines), v.TotalCents)
	}
	wantInvalid(t, invoicing.AddUnbilledTime(ctx, db, id, day(1), day(30)), "no unbilled time")
	wantNotFound(t, invoicing.AddUnbilledTime(ctx, db, uuid.New(), day(1), day(30)))

	// Saving keeps links on kept lines and releases those of removed lines.
	in := inputOf(v)
	in.Lines[0].Description = "Renamed"
	in.Lines = append(in.Lines[:1], line("Extra", "1", 100))
	if err := invoicing.Update(ctx, db, now, id, in); err != nil {
		t.Fatal(err)
	}
	after := get(t, db, id)
	if after.Lines[0].ID != v.Lines[0].ID || after.Lines[0].Description != "Renamed" || after.TotalCents != 15100 {
		t.Errorf("update: %+v", after)
	}
	if n := count(t, db, linked); n != 1 {
		t.Errorf("%d linked after removing lines", n)
	}

	// The client is fixed while time is linked.
	moved := inputOf(after)
	moved.ClientID = newClient(t, db)
	wantInvalid(t, invoicing.Update(ctx, db, now, id, moved), "client cannot change")

	if err := invoicing.Delete(ctx, db, id); err != nil {
		t.Fatal(err)
	}
	if n := count(t, db, linked); n != 0 {
		t.Errorf("%d linked after delete", n)
	}
}

func TestConcurrentTimeBilling(t *testing.T) {
	db := testutil.NewDB(t)
	ctx := testutil.OrgContext(t, db)
	client := newClient(t, db)
	for i := range 20 {
		addTime(t, db, client, nil, day(i+1), 3600)
	}
	var wg sync.WaitGroup
	errs := make([]error, 6)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = invoicing.CreateFromUnbilledTime(ctx, db, client, day(1), day(30), invoicing.DraftOptions{Now: now})
		}()
	}
	wg.Wait()
	wins := 0
	for _, err := range errs {
		if err == nil {
			wins++
		} else {
			wantInvalid(t, err, "no unbilled time")
		}
	}
	if wins != 1 || count(t, db, `SELECT sum(total_cents)::int FROM invoices`) != 200000 {
		t.Errorf("%d winners", wins)
	}
}

func TestUpdateValidation(t *testing.T) {
	db := testutil.NewDB(t)
	ctx := testutil.OrgContext(t, db)
	client := newClient(t, db)
	id := create(t, db, client, line("a", "1", 100))
	other := create(t, db, client, line("b", "1", 100))
	base := inputOf(get(t, db, id))

	in := base
	in.DueOn = dates.Date{}
	wantInvalid(t, invoicing.Update(ctx, db, now, id, in), "dates")

	in = base
	in.Lines = []invoicing.LineInput{inputOf(get(t, db, other)).Lines[0]}
	wantNotFound(t, invoicing.Update(ctx, db, now, id, in))
	in.Lines = []invoicing.LineInput{base.Lines[0], base.Lines[0]}
	wantNotFound(t, invoicing.Update(ctx, db, now, id, in))
	in = base
	in.ClientID = uuid.New()
	wantNotFound(t, invoicing.Update(ctx, db, now, id, in))
	wantNotFound(t, invoicing.Update(ctx, db, now, uuid.New(), base))
	if v := get(t, db, id); len(v.Lines) != 1 || v.TotalCents != 100 {
		t.Errorf("changed by rejected updates: %+v", v)
	}
}

func TestStatusRules(t *testing.T) {
	db := testutil.NewDB(t)
	ctx := testutil.OrgContext(t, db)
	client := newClient(t, db)
	addTime(t, db, client, nil, day(1), 3600)

	empty := create(t, db, client)
	wantInvalid(t, invoicing.MarkSent(ctx, db, empty, now), "Add a line")

	id, err := invoicing.CreateFromUnbilledTime(ctx, db, client, day(1), day(30), invoicing.DraftOptions{Now: now})
	if err != nil {
		t.Fatal(err)
	}
	pay := invoicing.PaymentInput{AmountCents: 100, PaidOn: today}
	_, err = invoicing.AddPayment(ctx, db, id, pay)
	wantInvalid(t, err, "sent invoices")

	if err := invoicing.MarkSent(ctx, db, id, now); err != nil {
		t.Fatal(err)
	}
	v := get(t, db, id)
	if v.Status != "sent" || v.SentAt == nil {
		t.Fatalf("%+v", v)
	}
	wantInvalid(t, invoicing.MarkSent(ctx, db, id, now), "Only drafts")
	wantInvalid(t, invoicing.Update(ctx, db, now, id, inputOf(v)), "Only drafts")
	wantInvalid(t, invoicing.Delete(ctx, db, id), "Only drafts")
	wantInvalid(t, invoicing.AddUnbilledTime(ctx, db, id, day(1), day(30)), "Only drafts")

	paymentID, err := invoicing.AddPayment(ctx, db, id, pay)
	if err != nil {
		t.Fatal(err)
	}
	wantInvalid(t, invoicing.Void(ctx, db, id), "payments")
	wantNotFound(t, invoicing.DeletePayment(ctx, db, empty, paymentID))
	if err := invoicing.DeletePayment(ctx, db, id, paymentID); err != nil {
		t.Fatal(err)
	}
	wantNotFound(t, invoicing.DeletePayment(ctx, db, id, paymentID))

	if err := invoicing.Void(ctx, db, id); err != nil {
		t.Fatal(err)
	}
	v = get(t, db, id)
	if v.Status != "void" || v.BalanceCents() != 0 || count(t, db, linked) != 0 {
		t.Errorf("void: %+v", v)
	}
	// Never revived.
	wantInvalid(t, invoicing.Void(ctx, db, id), "already void")
	wantInvalid(t, invoicing.MarkSent(ctx, db, id, now), "Only drafts")
	_, err = invoicing.AddPayment(ctx, db, id, pay)
	wantInvalid(t, err, "sent invoices")

	for _, err := range []error{
		invoicing.Void(ctx, db, uuid.New()), invoicing.Delete(ctx, db, uuid.New()),
		invoicing.MarkSent(ctx, db, uuid.New(), now),
	} {
		wantNotFound(t, err)
	}
	_, err = invoicing.Get(ctx, db, uuid.New())
	wantNotFound(t, err)
}

func TestImportedIsReadOnly(t *testing.T) {
	db := testutil.NewDB(t)
	ctx := testutil.OrgContext(t, db)
	client := newClient(t, db)
	insert := func(status, number string) uuid.UUID {
		id := queryID(t, db, `INSERT INTO invoices (client_id, number, status, issued_on, due_on, total_cents, source, external_id)
			VALUES ($1, $2, $3, '2026-01-01', '2026-02-01', 999, 'freshbooks', $2) RETURNING id`, client, number, status)
		exec(t, db, `INSERT INTO invoice_lines (invoice_id, description, unit_cents, amount_cents)
			VALUES ($1, 'old', 500, 500)`, id)
		return id
	}
	draft, sent := insert("draft", "A-1"), insert("sent", "A-2")
	const msg = "read-only"
	wantInvalid(t, invoicing.Update(ctx, db, now, draft, inputOf(get(t, db, draft))), msg)
	wantInvalid(t, invoicing.Delete(ctx, db, draft), msg)
	wantInvalid(t, invoicing.MarkSent(ctx, db, draft, now), msg)
	wantInvalid(t, invoicing.AddUnbilledTime(ctx, db, draft, day(1), day(2)), msg)

	// Payments are checked against the imported total, which stays as it was.
	if _, err := invoicing.AddPayment(ctx, db, sent, invoicing.PaymentInput{AmountCents: 999, PaidOn: today}); err != nil {
		t.Fatal(err)
	}
	if v := get(t, db, sent); v.TotalCents != 999 || v.DisplayStatus(today) != "paid" {
		t.Errorf("%+v", v)
	}
	if err := invoicing.Void(ctx, db, draft); err != nil {
		t.Fatal(err)
	}
	if v := get(t, db, draft); v.TotalCents != 999 {
		t.Errorf("total %d", v.TotalCents)
	}
}

func TestPayments(t *testing.T) {
	db := testutil.NewDB(t)
	ctx := testutil.OrgContext(t, db)
	client := newClient(t, db)
	id := create(t, db, client, line("a", "1", 1000))
	if err := invoicing.MarkSent(ctx, db, id, now); err != nil {
		t.Fatal(err)
	}
	for want, in := range map[string]invoicing.PaymentInput{
		"above 0":        {AmountCents: 0, PaidOn: today},
		"be above":       {AmountCents: -5, PaidOn: today},
		"more than":      {AmountCents: 1001, PaidOn: today},
		"payment date":   {AmountCents: 1},
		"100 characters": {AmountCents: 1, PaidOn: today, Method: strings.Repeat("m", 101)},
		"2000":           {AmountCents: 1, PaidOn: today, Note: strings.Repeat("n", 2001)},
	} {
		_, err := invoicing.AddPayment(ctx, db, id, in)
		wantInvalid(t, err, want)
	}
	_, err := invoicing.AddPayment(ctx, db, uuid.New(), invoicing.PaymentInput{AmountCents: 1, PaidOn: today})
	wantNotFound(t, err)

	// Ten payments of 300 against 1000: only three fit.
	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := invoicing.AddPayment(ctx, db, id, invoicing.PaymentInput{AmountCents: 300, PaidOn: today})
			if _, ok := apperr.Message(err); err != nil && !ok {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if v := get(t, db, id); v.PaidCents != 900 || len(v.Payments) != 3 || v.BalanceCents() != 100 {
		t.Errorf("paid %d", v.PaidCents)
	}
}

func TestListAndDisplayStatus(t *testing.T) {
	db := testutil.NewDB(t)
	ctx := testutil.OrgContext(t, db)
	client, other := newClient(t, db), newClient(t, db)
	make := func(c uuid.UUID, due dates.Date, paid int64, send bool) string {
		id, err := invoicing.Create(ctx, db, now, invoicing.Input{ClientID: c, IssuedOn: day(1), DueOn: due,
			Lines: []invoicing.LineInput{line("a", "1", 1000)}})
		if err != nil {
			t.Fatal(err)
		}
		if send {
			if err := invoicing.MarkSent(ctx, db, id, now); err != nil {
				t.Fatal(err)
			}
		}
		if paid > 0 {
			if _, err := invoicing.AddPayment(ctx, db, id, invoicing.PaymentInput{AmountCents: paid, PaidOn: today}); err != nil {
				t.Fatal(err)
			}
		}
		return get(t, db, id).Number
	}
	draft := make(client, day(1), 0, false)
	dueToday := make(client, today, 0, true)
	overdue := make(client, day(14), 100, true)
	partial := make(client, day(20), 100, true)
	paid := make(client, day(2), 1000, true)
	others := make(other, day(20), 0, true)

	for status, want := range map[string][]string{
		"":        {others, paid, partial, overdue, dueToday, draft},
		"draft":   {draft},
		"sent":    {others, paid, partial, overdue, dueToday},
		"overdue": {overdue},
		"partial": {partial},
		"paid":    {paid},
		"unpaid":  {others, partial, overdue, dueToday},
		"void":    nil,
	} {
		p, err := invoicing.List(ctx, db, now, invoicing.Filter{Status: status})
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, v := range p.Invoices {
			got = append(got, v.Number)
			if d := v.DisplayStatus(p.Today); status != "" && status != "unpaid" && status != "sent" && d != status {
				t.Errorf("%s filter returned %s showing %s", status, v.Number, d)
			}
		}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%q: %v, want %v", status, got, want)
		}
		if p.OutstandingCents != 3800 {
			t.Errorf("outstanding %d", p.OutstandingCents)
		}
	}
	p, err := invoicing.List(ctx, db, now, invoicing.Filter{ClientID: other})
	if err != nil || len(p.Invoices) != 1 || p.OutstandingCents != 1000 {
		t.Errorf("by client: %+v, %v", p, err)
	}
	_, err = invoicing.List(ctx, db, now, invoicing.Filter{Status: "nope"})
	wantInvalid(t, err, "status")

	exec(t, db, `INSERT INTO invoices (client_id, number, issued_on, due_on)
		SELECT $1, 'bulk-' || g, '2020-01-01', '2020-01-02' FROM generate_series(1, 50) g`, client)
	first, _ := invoicing.List(ctx, db, now, invoicing.Filter{})
	second, _ := invoicing.List(ctx, db, now, invoicing.Filter{Page: 2})
	if len(first.Invoices) != 50 || !first.HasNext || len(second.Invoices) != 6 || second.HasNext {
		t.Errorf("paging %d %d", len(first.Invoices), len(second.Invoices))
	}
}
