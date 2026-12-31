package reports

import (
	"archive/zip"
	"context"
	"database/sql"
	"encoding/csv"
	"fmt"
	"io"
	"strings"

	"ledger/internal/apperr"
	"ledger/internal/dates"
	"ledger/internal/expenses"
	"ledger/internal/orgctx"
)

// ExportTable is one table and the columns that leave the database. Columns are
// listed by name so a secret added later is not exported by accident. Sessions
// are left out entirely.
type ExportTable struct {
	Name    string
	Columns []string
	query   string // takes the org as $1
}

const imported = " source external_id source_data"

// ExportTables are the CSV downloads, in the order shown. Every query is written
// out in full and takes the org as $1: no table name is put into SQL at run
// time, so the SQL lint sees each one.
var ExportTables = []ExportTable{
	{
		Name:    "clients",
		Columns: []string{"id", "name", "contact", "email", "address", "default_rate_cents", "archived_at", "source", "external_id", "source_data", "created_at", "updated_at"},
		query:   `SELECT "id"::text, "name"::text, "contact"::text, "email"::text, "address"::text, "default_rate_cents"::text, "archived_at"::text, "source"::text, "external_id"::text, "source_data"::text, "created_at"::text, "updated_at"::text FROM clients WHERE org_id = $1 ORDER BY created_at, id`,
	},
	{
		Name:    "projects",
		Columns: []string{"id", "client_id", "name", "rate_cents", "archived_at", "source", "external_id", "source_data", "created_at", "updated_at"},
		query:   `SELECT "id"::text, "client_id"::text, "name"::text, "rate_cents"::text, "archived_at"::text, "source"::text, "external_id"::text, "source_data"::text, "created_at"::text, "updated_at"::text FROM projects WHERE org_id = $1 ORDER BY created_at, id`,
	},
	{
		Name:    "time_entries",
		Columns: []string{"id", "client_id", "project_id", "work_date", "duration_seconds", "started_at", "note", "billable", "invoice_line_id", "source", "external_id", "source_data", "created_at", "updated_at"},
		query:   `SELECT "id"::text, "client_id"::text, "project_id"::text, "work_date"::text, "duration_seconds"::text, "started_at"::text, "note"::text, "billable"::text, "invoice_line_id"::text, "source"::text, "external_id"::text, "source_data"::text, "created_at"::text, "updated_at"::text FROM time_entries WHERE org_id = $1 ORDER BY created_at, id`,
	},
	{
		Name:    "invoices",
		Columns: []string{"id", "client_id", "number", "status", "issued_on", "due_on", "subtotal_cents", "tax_cents", "total_cents", "notes", "sent_at", "source", "external_id", "source_data", "created_at", "updated_at"},
		query:   `SELECT "id"::text, "client_id"::text, "number"::text, "status"::text, "issued_on"::text, "due_on"::text, "subtotal_cents"::text, "tax_cents"::text, "total_cents"::text, "notes"::text, "sent_at"::text, "source"::text, "external_id"::text, "source_data"::text, "created_at"::text, "updated_at"::text FROM invoices WHERE org_id = $1 ORDER BY created_at, id`,
	},
	{
		Name:    "invoice_lines",
		Columns: []string{"id", "invoice_id", "description", "quantity", "unit_cents", "amount_cents", "tax_name", "tax_rate", "position", "created_at", "updated_at"},
		query:   `SELECT "id"::text, "invoice_id"::text, "description"::text, "quantity"::text, "unit_cents"::text, "amount_cents"::text, "tax_name"::text, "tax_rate"::text, "position"::text, "created_at"::text, "updated_at"::text FROM invoice_lines WHERE org_id = $1 ORDER BY created_at, id`,
	},
	{
		Name:    "payments",
		Columns: []string{"id", "invoice_id", "amount_cents", "paid_on", "method", "note", "source", "external_id", "source_data", "created_at", "updated_at"},
		query:   `SELECT "id"::text, "invoice_id"::text, "amount_cents"::text, "paid_on"::text, "method"::text, "note"::text, "source"::text, "external_id"::text, "source_data"::text, "created_at"::text, "updated_at"::text FROM payments WHERE org_id = $1 ORDER BY created_at, id`,
	},
	{
		Name:    "other_income",
		Columns: []string{"id", "received_on", "amount_cents", "payer", "category", "method", "note", "source", "external_id", "source_data", "created_at", "updated_at"},
		query:   `SELECT "id"::text, "received_on"::text, "amount_cents"::text, "payer"::text, "category"::text, "method"::text, "note"::text, "source"::text, "external_id"::text, "source_data"::text, "created_at"::text, "updated_at"::text FROM other_income WHERE org_id = $1 ORDER BY created_at, id`,
	},
	{
		Name:    "categories",
		Columns: []string{"id", "name", "schedule_c_line", "source", "external_id", "source_data", "created_at", "updated_at"},
		query:   `SELECT "id"::text, "name"::text, "schedule_c_line"::text, "source"::text, "external_id"::text, "source_data"::text, "created_at"::text, "updated_at"::text FROM categories WHERE org_id = $1 ORDER BY created_at, id`,
	},
	{
		Name:    "vendors",
		Columns: []string{"id", "name", "source", "external_id", "source_data", "created_at", "updated_at"},
		query:   `SELECT "id"::text, "name"::text, "source"::text, "external_id"::text, "source_data"::text, "created_at"::text, "updated_at"::text FROM vendors WHERE org_id = $1 ORDER BY created_at, id`,
	},
	{
		Name:    "expenses",
		Columns: []string{"id", "spent_on", "vendor_id", "category_id", "client_id", "amount_cents", "tax_cents", "note", "recurring_rule_id", "source", "external_id", "source_data", "created_at", "updated_at", "paid_by_user_id", "paid_back_on"},
		query:   `SELECT "id"::text, "spent_on"::text, "vendor_id"::text, "category_id"::text, "client_id"::text, "amount_cents"::text, "tax_cents"::text, "note"::text, "recurring_rule_id"::text, "source"::text, "external_id"::text, "source_data"::text, "created_at"::text, "updated_at"::text, "paid_by_user_id"::text, "paid_back_on"::text FROM expenses WHERE org_id = $1 ORDER BY created_at, id`,
	},
	{
		Name:    "receipts",
		Columns: strings.Fields("id expense_id filename content_type size_bytes created_at updated_at" + imported),
		query: `SELECT id::text, expense_id::text, filename, content_type, octet_length(bytes)::text,
			created_at::text, updated_at::text, source, external_id, source_data::text
			FROM receipts WHERE org_id = $1 ORDER BY created_at, id`,
	},
	{
		Name:    "recurring_rules",
		Columns: []string{"id", "vendor_id", "category_id", "client_id", "amount_cents", "tax_cents", "note", "frequency", "interval_count", "anchor_date", "next_on", "ends_on", "active", "source", "external_id", "source_data", "created_at", "updated_at"},
		query:   `SELECT "id"::text, "vendor_id"::text, "category_id"::text, "client_id"::text, "amount_cents"::text, "tax_cents"::text, "note"::text, "frequency"::text, "interval_count"::text, "anchor_date"::text, "next_on"::text, "ends_on"::text, "active"::text, "source"::text, "external_id"::text, "source_data"::text, "created_at"::text, "updated_at"::text FROM recurring_rules WHERE org_id = $1 ORDER BY created_at, id`,
	},
	{
		Name:    "recurring_runs",
		Columns: []string{"id", "rule_id", "occurs_on", "expense_id", "created_at", "updated_at"},
		query:   `SELECT "id"::text, "rule_id"::text, "occurs_on"::text, "expense_id"::text, "created_at"::text, "updated_at"::text FROM recurring_runs WHERE org_id = $1 ORDER BY created_at, id`,
	},
	{
		Name:    "trips",
		Columns: []string{"id", "driven_on", "miles", "origin", "destination", "purpose", "client_id", "source", "external_id", "source_data", "created_at", "updated_at"},
		query:   `SELECT "id"::text, "driven_on"::text, "miles"::text, "origin"::text, "destination"::text, "purpose"::text, "client_id"::text, "source"::text, "external_id"::text, "source_data"::text, "created_at"::text, "updated_at"::text FROM trips WHERE org_id = $1 ORDER BY created_at, id`,
	},
	{
		Name:    "mileage_rates",
		Columns: []string{"id", "effective_from", "cents_per_mile", "created_at", "updated_at"},
		query:   `SELECT "id"::text, "effective_from"::text, "cents_per_mile"::text, "created_at"::text, "updated_at"::text FROM mileage_rates WHERE org_id = $1 ORDER BY created_at, id`,
	},
	{
		Name:    "business_settings",
		Columns: []string{"id", "name", "address", "email", "next_invoice_number", "payment_instructions", "timezone", "cutover_at", "created_at", "updated_at"},
		query:   `SELECT "id"::text, "name"::text, "address"::text, "email"::text, "next_invoice_number"::text, "payment_instructions"::text, "timezone"::text, "cutover_at"::text, "created_at"::text, "updated_at"::text FROM business_settings WHERE org_id = $1 ORDER BY created_at, id`,
	},
	{
		Name:    "users",
		Columns: []string{"id", "email", "created_at", "updated_at"},
		query:   `SELECT "id"::text, "email"::text, "created_at"::text, "updated_at"::text FROM users WHERE id IN (SELECT user_id FROM memberships WHERE org_id = $1) ORDER BY created_at, id`,
	},
	{
		Name:    "api_tokens",
		Columns: []string{"id", "name", "can_write", "created_by_user_id", "last_used_at", "revoked_at", "created_at", "updated_at"},
		query:   `SELECT "id"::text, "name"::text, "can_write"::text, "created_by_user_id"::text, "last_used_at"::text, "revoked_at"::text, "created_at"::text, "updated_at"::text FROM api_tokens WHERE org_id = $1 ORDER BY created_at, id`,
	},
}

// sharedTime is the time_entries table of an org with two or more members: it
// also says who logged each entry, by the part of their email before "@".
var sharedTime = ExportTable{
	Name:    "time_entries",
	Columns: []string{"id", "client_id", "project_id", "work_date", "duration_seconds", "started_at", "note", "billable", "invoice_line_id", "source", "external_id", "source_data", "created_at", "updated_at", "logged_by"},
	query:   `SELECT t."id"::text, t."client_id"::text, t."project_id"::text, t."work_date"::text, t."duration_seconds"::text, t."started_at"::text, t."note"::text, t."billable"::text, t."invoice_line_id"::text, t."source"::text, t."external_id"::text, t."source_data"::text, t."created_at"::text, t."updated_at"::text, split_part(u."email", '@', 1) FROM time_entries t LEFT JOIN users u ON u.id = t.user_id WHERE t.org_id = $1 ORDER BY t.created_at, t.id`,
}

// Stream is an export whose query has started. Write it once, then Close it.
type Stream struct {
	rows  *sql.Rows
	write func(io.Writer, *sql.Rows) error
}

// Write sends the whole file, holding one row at a time.
func (s *Stream) Write(w io.Writer) error { return s.write(w, s.rows) }

// Close releases the query.
func (s *Stream) Close() error { return s.rows.Close() }

// OpenTable starts the CSV of one table.
func OpenTable(ctx context.Context, db *sql.DB, name string) (*Stream, error) {
	for _, t := range ExportTables {
		if t.Name != name {
			continue
		}
		org, err := orgctx.From(ctx)
		if err != nil {
			return nil, err
		}
		if name == sharedTime.Name {
			var members int
			if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM memberships WHERE org_id = $1`, org).Scan(&members); err != nil {
				return nil, fmt.Errorf("export %s: %w", name, err)
			}
			if members > 1 {
				t = sharedTime
			}
		}
		rows, err := db.QueryContext(ctx, t.query, org)
		if err != nil {
			return nil, fmt.Errorf("export %s: %w", name, err)
		}
		return &Stream{rows, t.writeCSV}, nil
	}
	return nil, apperr.ErrNotFound
}

func (t ExportTable) writeCSV(out io.Writer, rows *sql.Rows) error {
	w := csv.NewWriter(out)
	if err := w.Write(t.Columns); err != nil {
		return err
	}
	values := make([]sql.NullString, len(t.Columns))
	dest := make([]any, len(values))
	for i := range values {
		dest[i] = &values[i]
	}
	cells := make([]string, len(values))
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			return fmt.Errorf("export %s: %w", t.Name, err)
		}
		for i, v := range values {
			cells[i] = v.String
		}
		if err := writeRow(w, cells...); err != nil {
			return err
		}
	}
	w.Flush()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("export %s: %w", t.Name, err)
	}
	return w.Error()
}

// OpenReceipts starts a zip of every receipt, with manifest.csv mapping each
// file to its expense.
func OpenReceipts(ctx context.Context, db *sql.DB) (*Stream, error) {
	org, err := orgctx.From(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `
		SELECT r.id::text, r.expense_id::text, r.filename, r.content_type,
		       e.spent_on, COALESCE(v.name, ''), e.amount_cents, r.bytes
		FROM receipts r
		JOIN expenses e ON e.id = r.expense_id AND e.org_id = r.org_id
		LEFT JOIN vendors v ON v.id = e.vendor_id AND v.org_id = e.org_id
		WHERE r.org_id = $1
		ORDER BY e.spent_on, r.id`, org)
	if err != nil {
		return nil, fmt.Errorf("export receipts: %w", err)
	}
	return &Stream{rows, writeReceipts}, nil
}

// writeReceipts leaves the zip without its directory on an error, so a partial
// download does not open as if it were complete.
func writeReceipts(out io.Writer, rows *sql.Rows) error {
	z := zip.NewWriter(out)
	manifest := [][]string{{"file", "receipt_id", "expense_id", "spent_on", "vendor", "amount"}}
	for rows.Next() {
		var (
			id, expenseID, filename, contentType, vendor string
			spent                                        dates.Date
			cents                                        int64
			data                                         []byte
		)
		if err := rows.Scan(&id, &expenseID, &filename, &contentType, &spent, &vendor, &cents, &data); err != nil {
			return fmt.Errorf("export receipts: %w", err)
		}
		// The receipt id makes it unique; the stored name may be anything.
		name := spent.String() + "_" + id + "_" + expenses.SafeFilename(filename, contentType)
		// Stored, not deflated: images and PDFs are already compressed.
		f, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store, Modified: spent.Time()})
		if err != nil {
			return err
		}
		if _, err := f.Write(data); err != nil {
			return err
		}
		manifest = append(manifest, []string{name, id, expenseID, spent.String(), vendor, amount(cents)})
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("export receipts: %w", err)
	}
	f, err := z.Create("manifest.csv")
	if err != nil {
		return err
	}
	if err := writeAll(f, manifest); err != nil {
		return err
	}
	return z.Close()
}
