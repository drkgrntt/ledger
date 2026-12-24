package invoicing

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"ledger/internal/apperr"
	"ledger/internal/dates"
	"ledger/internal/money"
	"ledger/internal/orgctx"
)

// Payment is money received against an invoice. It only records; nothing moves.
type Payment struct {
	ID          uuid.UUID
	AmountCents int64
	PaidOn      dates.Date
	Method      string
	Note        string
}

// PaymentInput is a payment to record.
type PaymentInput struct {
	AmountCents int64
	PaidOn      dates.Date
	Method      string
	Note        string
}

// AddPayment records a payment of at most the balance on a sent invoice.
func AddPayment(ctx context.Context, db *sql.DB, invoiceID uuid.UUID, in PaymentInput) (uuid.UUID, error) {
	in.Method, in.Note = strings.TrimSpace(in.Method), cleanText(in.Note)
	var id uuid.UUID
	org, err := orgctx.From(ctx)
	if err != nil {
		return id, err
	}
	// The invoice lock makes concurrent payments take turns.
	err = inTx(ctx, db, func(tx *sql.Tx) error {
		v, err := lockInvoice(ctx, tx, invoiceID)
		if err != nil {
			return err
		}
		if v.status != StatusSent {
			return apperr.Invalid("Payments can only be recorded on sent invoices.")
		}
		switch {
		case in.AmountCents <= 0:
			return apperr.Invalid("The payment must be above 0.")
		case in.PaidOn.IsZero():
			return apperr.Invalid("Enter the payment date.")
		case tooLong(in.Method, maxShort):
			return apperr.Invalid("The method is limited to 100 characters.")
		case tooLong(in.Note, maxNotes):
			return apperr.Invalid("The note is limited to 2000 characters.")
		}
		var paid int64
		if err := tx.QueryRowContext(ctx,
			`SELECT COALESCE(SUM(amount_cents), 0)::bigint FROM payments WHERE invoice_id = $1 AND org_id = $2`,
			invoiceID, org).Scan(&paid); err != nil {
			return fmt.Errorf("sum payments: %w", err)
		}
		if balance := v.total - paid; in.AmountCents > balance {
			return apperr.Invalid("The payment is more than the balance of " + money.Format(balance) + ".")
		}
		err = tx.QueryRowContext(ctx, `
			INSERT INTO payments (org_id, invoice_id, amount_cents, paid_on, method, note)
			VALUES ($6, $1, $2, $3, $4, $5) RETURNING id`,
			invoiceID, in.AmountCents, in.PaidOn, in.Method, in.Note, org).Scan(&id)
		if err != nil {
			return fmt.Errorf("insert payment: %w", err)
		}
		return nil
	})
	if err != nil {
		return uuid.Nil, err
	}
	return id, nil
}

// DeletePayment removes a payment entered by mistake.
func DeletePayment(ctx context.Context, db *sql.DB, invoiceID, paymentID uuid.UUID) error {
	org, err := orgctx.From(ctx)
	if err != nil {
		return err
	}
	return inTx(ctx, db, func(tx *sql.Tx) error {
		if _, err := lockInvoice(ctx, tx, invoiceID); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx,
			`DELETE FROM payments WHERE id = $1 AND invoice_id = $2 AND org_id = $3`, paymentID, invoiceID, org)
		if err != nil {
			return fmt.Errorf("delete payment: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("delete payment: %w", err)
		}
		if n == 0 {
			return apperr.ErrNotFound
		}
		return nil
	})
}
