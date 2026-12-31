package expenses

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"path"
	"slices"
	"strings"

	"github.com/google/uuid"

	"ledger/internal/apperr"
	"ledger/internal/demo"
	"ledger/internal/orgctx"
)

// MaxReceiptBytes is the largest receipt accepted.
const MaxReceiptBytes = 10 << 20

const (
	maxReceipts     = 100
	maxFilenameStem = 80
)

// receiptTypes maps each accepted content type to its extensions, preferred first.
var receiptTypes = map[string][]string{
	"image/jpeg":      {".jpg", ".jpeg"},
	"image/png":       {".png"},
	"image/webp":      {".webp"},
	"image/gif":       {".gif"},
	"application/pdf": {".pdf"},
}

// Receipt is a file attached to an expense. Data is only set by GetReceipt.
type Receipt struct {
	ID          uuid.UUID
	ExpenseID   uuid.UUID
	Filename    string
	ContentType string
	Size        int64
	Data        []byte
}

// ReceiptInput is an uploaded file. The type is read from Data alone.
type ReceiptInput struct {
	ExpenseID uuid.UUID
	Filename  string
	Data      []byte
}

// AddReceipt stores a file against an expense.
func AddReceipt(ctx context.Context, db *sql.DB, in ReceiptInput) (uuid.UUID, error) {
	var id uuid.UUID
	if len(in.Data) == 0 {
		return id, apperr.Invalid("Choose a file that isn't empty.")
	}
	if len(in.Data) > MaxReceiptBytes {
		return id, apperr.Invalid("Receipts can be at most 10 MB.")
	}
	contentType := http.DetectContentType(in.Data)
	if receiptTypes[contentType] == nil {
		return id, apperr.Invalid("Receipts must be a JPEG, PNG, WEBP, GIF or PDF file.")
	}
	org, err := orgctx.From(ctx)
	if err != nil {
		return id, err
	}
	// The demo login is shared, so it can't be used to host files.
	if org == demo.OrgID {
		return id, apperr.Invalid("The demo account can't upload files.")
	}
	// The SELECT makes a missing expense, or another org's, insert nothing, and
	// gives the receipt its expense's org.
	err = db.QueryRowContext(ctx, `
		INSERT INTO receipts (org_id, expense_id, filename, content_type, bytes)
		SELECT org_id, id, $2, $3, $4 FROM expenses WHERE id = $1 AND org_id = $5
		RETURNING id`,
		in.ExpenseID, SafeFilename(in.Filename, contentType), contentType, in.Data, org).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return id, apperr.ErrNotFound
	}
	if err != nil {
		return id, fmt.Errorf("add receipt: %w", err)
	}
	return id, nil
}

// Receipts describes an expense's files without loading them.
func Receipts(ctx context.Context, db *sql.DB, expenseID uuid.UUID) ([]Receipt, error) {
	org, err := orgctx.From(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `
		SELECT id, expense_id, filename, content_type, octet_length(bytes)
		FROM receipts WHERE org_id = $3 AND expense_id = $1 ORDER BY created_at, id LIMIT $2`, expenseID, maxReceipts, org)
	if err != nil {
		return nil, fmt.Errorf("list receipts: %w", err)
	}
	defer rows.Close()
	var out []Receipt
	for rows.Next() {
		var r Receipt
		if err := rows.Scan(&r.ID, &r.ExpenseID, &r.Filename, &r.ContentType, &r.Size); err != nil {
			return nil, fmt.Errorf("list receipts: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetReceipt loads one file of one expense.
func GetReceipt(ctx context.Context, db *sql.DB, expenseID, id uuid.UUID) (Receipt, error) {
	org, err := orgctx.From(ctx)
	if err != nil {
		return Receipt{}, err
	}
	r := Receipt{ID: id, ExpenseID: expenseID}
	err = db.QueryRowContext(ctx,
		`SELECT filename, content_type, bytes FROM receipts WHERE id = $1 AND expense_id = $2 AND org_id = $3`, id, expenseID, org).
		Scan(&r.Filename, &r.ContentType, &r.Data)
	if errors.Is(err, sql.ErrNoRows) {
		return Receipt{}, apperr.ErrNotFound
	}
	if err != nil {
		return Receipt{}, fmt.Errorf("get receipt: %w", err)
	}
	r.Size = int64(len(r.Data))
	return r, nil
}

// DeleteReceipt removes one file of one expense.
func DeleteReceipt(ctx context.Context, db *sql.DB, expenseID, id uuid.UUID) error {
	org, err := orgctx.From(ctx)
	if err != nil {
		return err
	}
	res, err := db.ExecContext(ctx, `DELETE FROM receipts WHERE id = $1 AND expense_id = $2 AND org_id = $3`, id, expenseID, org)
	if err := affected(res, err); err != nil {
		return fmt.Errorf("delete receipt: %w", err)
	}
	return nil
}

// SafeFilename reduces name to ASCII letters, digits, dot, dash, underscore and
// space, and gives it an extension that matches contentType. It is safe inside
// a quoted Content-Disposition value.
func SafeFilename(name, contentType string) string {
	name = path.Base(strings.ReplaceAll(name, `\`, "/"))
	ext := path.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	stem = strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', strings.ContainsRune(".-_ ", r):
			return r
		}
		return '_'
	}, stem)
	stem = strings.Trim(stem, ". ")
	if len(stem) > maxFilenameStem {
		stem = strings.TrimRight(stem[:maxFilenameStem], ". ")
	}
	if stem == "" {
		stem = "receipt"
	}
	allowed := receiptTypes[contentType]
	if !slices.Contains(allowed, strings.ToLower(ext)) {
		ext = ".bin"
		if len(allowed) > 0 {
			ext = allowed[0]
		}
	}
	return stem + strings.ToLower(ext)
}

// ServedType is the content type to send for a stored one, which an import
// could have set to anything.
func ServedType(contentType string) string {
	if receiptTypes[contentType] == nil {
		return "application/octet-stream"
	}
	return contentType
}
