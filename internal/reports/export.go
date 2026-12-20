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
)

// ExportTable is one table and the columns that leave the database. Columns are
// listed by name so a secret added later is not exported by accident. Sessions
// are left out entirely.
type ExportTable struct {
	Name    string
	Columns []string
	query   string // overrides the plain select
}

const imported = " source external_id source_data"

func table(name, columns string) ExportTable {
	return ExportTable{Name: name, Columns: strings.Fields("id " + columns + " created_at updated_at")}
}

// ExportTables are the CSV downloads, in the order shown.
var ExportTables = []ExportTable{
	table("clients", "name contact email address default_rate_cents archived_at"+imported),
	table("projects", "client_id name rate_cents archived_at"+imported),
	table("time_entries", "client_id project_id work_date duration_seconds started_at note billable invoice_line_id"+imported),
	table("invoices", "client_id number status issued_on due_on subtotal_cents tax_cents total_cents notes sent_at"+imported),
	table("invoice_lines", "invoice_id description quantity unit_cents amount_cents tax_name tax_rate position"),
	table("payments", "invoice_id amount_cents paid_on method note"+imported),
	table("other_income", "received_on amount_cents payer category method note"+imported),
	table("categories", "name schedule_c_line"+imported),
	table("vendors", "name"+imported),
	table("expenses", "spent_on vendor_id category_id client_id amount_cents tax_cents note recurring_rule_id"+imported),
	{
		Name:    "receipts",
		Columns: strings.Fields("id expense_id filename content_type size_bytes created_at updated_at" + imported),
		query: `SELECT id::text, expense_id::text, filename, content_type, octet_length(bytes)::text,
			created_at::text, updated_at::text, source, external_id, source_data::text
			FROM receipts ORDER BY created_at, id`,
	},
	table("recurring_rules", "vendor_id category_id client_id amount_cents tax_cents note frequency interval_count anchor_date next_on ends_on active"+imported),
	table("recurring_runs", "rule_id occurs_on expense_id"),
	table("trips", "driven_on miles origin destination purpose client_id"+imported),
	table("mileage_rates", "effective_from cents_per_mile"),
	table("business_settings", "singleton name address email next_invoice_number payment_instructions timezone cutover_at"),
	table("users", "email"),
	table("api_tokens", "name can_write last_used_at revoked_at"),
}

func (t ExportTable) selectSQL() string {
	if t.query != "" {
		return t.query
	}
	cols := make([]string, len(t.Columns))
	for i, c := range t.Columns {
		cols[i] = `"` + c + `"::text`
	}
	// Both names come from the list above, never from a request.
	return "SELECT " + strings.Join(cols, ", ") + ` FROM "` + t.Name + `" ORDER BY created_at, id`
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
		rows, err := db.QueryContext(ctx, t.selectSQL())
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
	rows, err := db.QueryContext(ctx, `
		SELECT r.id::text, r.expense_id::text, r.filename, r.content_type,
		       e.spent_on, COALESCE(v.name, ''), e.amount_cents, r.bytes
		FROM receipts r
		JOIN expenses e ON e.id = r.expense_id
		LEFT JOIN vendors v ON v.id = e.vendor_id
		ORDER BY e.spent_on, r.id`)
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
