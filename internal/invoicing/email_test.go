package invoicing_test

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"ledger/internal/apperr"
	"ledger/internal/invoicing"
	"ledger/internal/mail"
	"ledger/internal/testutil"
)

type fakeSender struct {
	sent  []mail.Message
	err   error
	block func()
}

func (f *fakeSender) Send(_ context.Context, m mail.Message) error {
	if f.block != nil {
		f.block()
	}
	if f.err != nil {
		return f.err
	}
	f.sent = append(f.sent, m)
	return nil
}

var goodEmail = invoicing.Email{To: "client@example.com", Subject: "Invoice", Message: "Attached.\r\nThanks"}

func emailSetup(t *testing.T) (*sql.DB, uuid.UUID) {
	db := testutil.NewDB(t)
	testutil.OrgContext(t, db)
	exec(t, db, `UPDATE business_settings SET email = 'me@biz.example'`)
	return db, create(t, db, newClient(t, db), line("Work", "1", 5000))
}

func TestSendInvoice(t *testing.T) {
	t.Parallel()
	db, id := emailSetup(t)
	ctx := testutil.ContextOf(t, db)
	f := &fakeSender{}
	if err := invoicing.Send(ctx, db, f, id, now, goodEmail); err != nil {
		t.Fatal(err)
	}
	m := f.sent[0]
	if m.To != "client@example.com" || m.ReplyTo != "me@biz.example" || m.Text != "Attached.\nThanks" ||
		m.Attachment.Name != "invoice-0000001.pdf" || !strings.HasPrefix(string(m.Attachment.Data), "%PDF-") {
		t.Errorf("message: %+v", m)
	}
	v := get(t, db, id)
	if v.Status != invoicing.StatusSent || v.SentAt == nil || !v.SentAt.Equal(now) {
		t.Errorf("invoice: %s %v", v.Status, v.SentAt)
	}
	// Resending is allowed and records the latest send.
	later := now.Add(time.Hour)
	if err := invoicing.Send(ctx, db, f, id, later, goodEmail); err != nil {
		t.Fatal(err)
	}
	if v := get(t, db, id); len(f.sent) != 2 || !v.SentAt.Equal(later) {
		t.Errorf("resend: %d %v", len(f.sent), v.SentAt)
	}
}

func TestSendRefusals(t *testing.T) {
	t.Parallel()
	db, id := emailSetup(t)
	ctx := testutil.ContextOf(t, db)
	client := get(t, db, id).ClientID
	empty := create(t, db, client)
	zero := create(t, db, client, line("Free", "1", 0))
	void := create(t, db, client, line("Work", "1", 100))
	if err := invoicing.Void(ctx, db, void); err != nil {
		t.Fatal(err)
	}
	imported := create(t, db, client, line("Old", "1", 100))
	exec(t, db, `UPDATE invoices SET source = 'freshbooks', external_id = '1' WHERE id = $1`, imported)

	with := func(change func(*invoicing.Email)) invoicing.Email {
		e := goodEmail
		change(&e)
		return e
	}
	f := &fakeSender{}
	for name, c := range map[string]struct {
		id   uuid.UUID
		e    invoicing.Email
		want string
	}{
		"no recipient":    {id, with(func(e *invoicing.Email) { e.To = " " }), "recipient"},
		"bad recipient":   {id, with(func(e *invoicing.Email) { e.To = "nope" }), "one recipient"},
		"two recipients":  {id, with(func(e *invoicing.Email) { e.To = "a@b.co, c@d.co" }), "one recipient"},
		"named recipient": {id, with(func(e *invoicing.Email) { e.To = "X <a@b.co>" }), "one recipient"},
		"header in to":    {id, with(func(e *invoicing.Email) { e.To = "a@b.co\r\nBcc: x@y.co" }), "one recipient"},
		"header in subj":  {id, with(func(e *invoicing.Email) { e.Subject = "Hi\nBcc: x@y.co" }), "single line"},
		"no subject":      {id, with(func(e *invoicing.Email) { e.Subject = "" }), "subject"},
		"long subject":    {id, with(func(e *invoicing.Email) { e.Subject = strings.Repeat("a", 201) }), "200"},
		"no message":      {id, with(func(e *invoicing.Email) { e.Message = "  " }), "message"},
		"long message":    {id, with(func(e *invoicing.Email) { e.Message = strings.Repeat("a", 5001) }), "5000"},
		"no lines":        {empty, goodEmail, "Add a line"},
		"zero total":      {zero, goodEmail, "total is 0"},
		"void":            {void, goodEmail, "void"},
		"imported draft":  {imported, goodEmail, "read-only"},
	} {
		t.Run(name, func(t *testing.T) {
			wantInvalid(t, invoicing.Send(ctx, db, f, c.id, now, c.e), c.want)
		})
	}
	wantInvalid(t, invoicing.Send(ctx, db, nil, id, now, goodEmail), "not configured")
	if err := invoicing.Send(ctx, db, f, uuid.New(), now, goodEmail); !errors.Is(err, apperr.ErrNotFound) {
		t.Errorf("unknown: %v", err)
	}
	exec(t, db, `UPDATE business_settings SET email = ''`)
	wantInvalid(t, invoicing.Send(ctx, db, f, id, now, goodEmail), "business email")
	if len(f.sent) != 0 {
		t.Errorf("sent %d", len(f.sent))
	}
	if n := count(t, db, `SELECT count(*) FROM invoices WHERE status = 'sent' OR sent_at IS NOT NULL`); n != 0 {
		t.Errorf("%d marked sent", n)
	}
}

func TestSendFailureChangesNothing(t *testing.T) {
	t.Parallel()
	db, id := emailSetup(t)
	ctx := testutil.ContextOf(t, db)
	for err, want := range map[error]string{
		errors.New("401 from provider"): "could not be sent",
		context.DeadlineExceeded:        "may still arrive",
	} {
		wantInvalid(t, invoicing.Send(ctx, db, &fakeSender{err: err}, id, now, goodEmail), want)
		if v := get(t, db, id); v.Status != invoicing.StatusDraft || v.SentAt != nil {
			t.Errorf("changed: %s %v", v.Status, v.SentAt)
		}
	}
}

// While one send is in flight a second is refused and an edit waits, so the
// invoice that was emailed is the one marked sent.
func TestSendHoldsTheInvoice(t *testing.T) {
	t.Parallel()
	db, id := emailSetup(t)
	ctx := testutil.ContextOf(t, db)
	in := inputOf(get(t, db, id))
	in.Lines[0].UnitCents = 9999

	started, release := make(chan struct{}), make(chan struct{})
	slow := &fakeSender{block: func() { close(started); <-release }}
	first, edit := make(chan error, 1), make(chan error, 1)
	go func() { first <- invoicing.Send(ctx, db, slow, id, now, goodEmail) }()
	<-started

	second := &fakeSender{}
	wantInvalid(t, invoicing.Send(ctx, db, second, id, now, goodEmail), "right now")
	go func() { edit <- invoicing.Update(ctx, db, now, id, in) }()
	select {
	case err := <-edit:
		t.Errorf("edit did not wait: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	close(release)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	wantInvalid(t, <-edit, "Only drafts")
	if v := get(t, db, id); v.TotalCents != 5000 || v.Status != invoicing.StatusSent ||
		len(slow.sent) != 1 || len(second.sent) != 0 {
		t.Errorf("after: %d %s %d %d", v.TotalCents, v.Status, len(slow.sent), len(second.sent))
	}
}

func TestDefaultEmail(t *testing.T) {
	e := invoicing.DefaultEmail(invoicing.Invoice{Number: "0000007", TotalCents: 123456, DueOn: day(30)}, "My Co", "a@b.co")
	if e.To != "a@b.co" || e.Subject != "Invoice 0000007 from My Co" ||
		!strings.Contains(e.Message, "1,234.56") || !strings.Contains(e.Message, "2026-06-30") {
		t.Errorf("%+v", e)
	}
}
