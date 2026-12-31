package invoicing

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	netmail "net/mail"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"ledger/internal/apperr"
	"ledger/internal/demo"
	"ledger/internal/mail"
	"ledger/internal/money"
	"ledger/internal/orgctx"
	"ledger/internal/settings"
)

const (
	maxAddress = 254
	maxSubject = 200
	maxMessage = 5000

	renderTimeout = 20 * time.Second
	sendTimeout   = 30 * time.Second
)

// Email is what the person fills in to send an invoice.
type Email struct{ To, Subject, Message string }

// DefaultEmail is the text the send form starts with.
func DefaultEmail(v Invoice, businessName, clientEmail string) Email {
	subject := "Invoice " + v.Number
	if businessName != "" {
		subject += " from " + businessName
	}
	message := fmt.Sprintf("Hello,\n\nPlease find attached invoice %s for %s, due %s.\n\nThank you.",
		v.Number, money.Format(v.TotalCents), v.DueOn)
	if businessName != "" {
		message += "\n" + businessName
	}
	return Email{To: clientEmail, Subject: subject, Message: message}
}

// cleanEmail validates the fields. Header values may not hold control
// characters, which would allow extra headers to be injected.
func cleanEmail(e Email) (Email, error) {
	if strings.ContainsFunc(e.To, unicode.IsControl) {
		return e, apperr.Invalid("Enter one recipient email address.")
	}
	if strings.ContainsFunc(e.Subject, unicode.IsControl) {
		return e, apperr.Invalid("The subject must be a single line.")
	}
	e.To, e.Subject, e.Message = strings.TrimSpace(e.To), strings.TrimSpace(e.Subject), cleanText(e.Message)
	a, err := netmail.ParseAddress(e.To)
	switch {
	case e.To == "":
		return e, apperr.Invalid("Enter the recipient's email address.")
	case err != nil || a.Address != e.To || len(e.To) > maxAddress:
		return e, apperr.Invalid("Enter one recipient email address.")
	case e.Subject == "":
		return e, apperr.Invalid("Enter a subject.")
	case tooLong(e.Subject, maxSubject):
		return e, apperr.Invalid("The subject is limited to 200 characters.")
	case e.Message == "":
		return e, apperr.Invalid("Enter a message.")
	case tooLong(e.Message, maxMessage):
		return e, apperr.Invalid("The message is limited to 5000 characters.")
	}
	return e, nil
}

// CanEmail reports whether this invoice may be emailed: a draft or sent one.
// Imported drafts are read-only, so they cannot become sent.
func (v Invoice) CanEmail() bool { return v.Status == StatusSent || v.Editable() }

// Send emails the invoice with its PDF and marks it sent. The invoice stays
// locked from before the PDF is rendered until it is marked, so what was
// emailed is what gets marked and two sends cannot overlap. Nothing changes
// unless the mail provider accepts the message.
func Send(ctx context.Context, db *sql.DB, sender mail.Sender, id uuid.UUID, now time.Time, e Email) error {
	org, err := orgctx.From(ctx)
	if err != nil {
		return err
	}
	if org == demo.OrgID {
		return apperr.Invalid("The demo account cannot send email.")
	}
	if sender == nil {
		return apperr.Invalid("Email is not configured.")
	}
	e, err = cleanEmail(e)
	if err != nil {
		return err
	}
	// Once the provider has the message, a canceled request must not roll back
	// the mark. The slow steps have their own timeouts.
	ctx = context.WithoutCancel(ctx)
	accepted := false
	err = inTx(ctx, db, func(tx *sql.Tx) error {
		if err := lockForSend(ctx, tx, id); err != nil {
			return err
		}
		m, err := prepareMessage(ctx, db, id, e)
		if err != nil {
			return err
		}
		sendCtx, cancel := context.WithTimeout(ctx, sendTimeout)
		defer cancel()
		if err := sender.Send(sendCtx, m); err != nil {
			slog.Error("send invoice email", "invoice", id, "error", err)
			if errors.Is(err, context.DeadlineExceeded) {
				return apperr.Invalid("The email provider did not answer in time, so the invoice is unchanged. " +
					"The email may still arrive: check before sending again.")
			}
			return apperr.Invalid("The email could not be sent, so the invoice is unchanged. Details are in the log.")
		}
		accepted = true
		if _, err := tx.ExecContext(ctx,
			`UPDATE invoices SET status = 'sent', sent_at = $2 WHERE id = $1 AND org_id = $3`, id, now, org); err != nil {
			return fmt.Errorf("mark sent: %w", err)
		}
		return nil
	})
	if err != nil && accepted {
		slog.Error("invoice emailed but not marked sent", "invoice", id, "error", err)
		return apperr.Invalid("The email WAS sent, but the invoice could not be marked sent. Do not send it again.")
	}
	return err
}

// lockForSend holds the invoice row. It does not wait for another holder, so a
// double submit fails instead of sending a second email.
func lockForSend(ctx context.Context, tx *sql.Tx, id uuid.UUID) error {
	var status string
	var imported bool
	org, err := orgctx.From(ctx)
	if err != nil {
		return err
	}
	err = tx.QueryRowContext(ctx, `
		SELECT status, source IS NOT NULL FROM invoices WHERE id = $1 AND org_id = $2 FOR UPDATE NOWAIT`,
		id, org).Scan(&status, &imported)
	var pgErr *pgconn.PgError
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return apperr.ErrNotFound
	case errors.As(err, &pgErr) && pgErr.Code == "55P03": // lock_not_available
		return apperr.Invalid("This invoice is being sent or changed right now. Reload before trying again.")
	case err != nil:
		return fmt.Errorf("lock invoice: %w", err)
	case status == StatusVoid:
		return apperr.Invalid("A void invoice cannot be sent.")
	case status == StatusDraft && imported:
		return apperr.Invalid("Imported invoices are read-only.")
	}
	return nil
}

// prepareMessage renders the locked invoice. It reads outside the transaction,
// which is safe because every invoice change takes the row lock first.
func prepareMessage(ctx context.Context, db *sql.DB, id uuid.UUID, e Email) (mail.Message, error) {
	ctx, cancel := context.WithTimeout(ctx, renderTimeout)
	defer cancel()
	v, err := Get(ctx, db, id)
	if err != nil {
		return mail.Message{}, err
	}
	if v.Status == StatusDraft {
		if len(v.Lines) == 0 {
			return mail.Message{}, apperr.Invalid("Add a line before sending.")
		}
		if v.TotalCents == 0 {
			return mail.Message{}, apperr.Invalid("The total is 0, so there is nothing to send.")
		}
	}
	biz, err := settings.New(db).Get(ctx)
	if err != nil {
		return mail.Message{}, err
	}
	if biz.Email == "" {
		return mail.Message{}, apperr.Invalid("Set the business email in Settings first; replies go to it.")
	}
	pdf, name, err := PDF(ctx, db, id)
	if err != nil {
		return mail.Message{}, err
	}
	return mail.Message{
		To: e.To, FromName: biz.Name, ReplyTo: biz.Email, Subject: e.Subject, Text: e.Message,
		Attachment: &mail.Attachment{Name: name, Data: pdf},
	}, nil
}
