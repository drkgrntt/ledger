package database_test

import (
	"database/sql"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"ledger/internal/testutil"
)

// Every table is owned by an org or is on the short global list. There is no
// third kind. A new table must be added to one of these lists on purpose.
var (
	ownedTables  = []string{"clients", "projects", "invoices", "invoice_lines", "time_entries", "payments", "categories", "vendors", "recurring_rules", "expenses", "receipts", "recurring_runs", "trips", "mileage_rates", "other_income", "business_settings", "api_tokens", "sessions", "invites", "oauth_grants", "oauth_tokens", "usage_counts"}
	globalTables = []string{"users", "orgs", "memberships", "goose_db_version", "oauth_clients"}
)

var firstIndexColumn = regexp.MustCompile(`USING \w+ \(([^,)]+)`)

// tenancyProblems lists every way the schema breaks the tenancy rules.
func tenancyProblems(db *sql.DB, owned, global []string) ([]string, error) {
	var problems []string

	rows, err := db.Query(`SELECT table_name FROM information_schema.tables
		WHERE table_schema = 'public' AND table_type = 'BASE TABLE' ORDER BY 1`)
	if err != nil {
		return nil, err
	}
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		tables = append(tables, name)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()

	for _, name := range tables {
		if !slices.Contains(owned, name) && !slices.Contains(global, name) {
			problems = append(problems, fmt.Sprintf("table %s is neither owned nor global", name))
		}
	}
	for _, name := range append(slices.Clone(owned), "orgs", "memberships") {
		if !slices.Contains(tables, name) {
			problems = append(problems, fmt.Sprintf("table %s does not exist", name))
		}
	}

	for _, name := range owned {
		var typ, nullable string
		err := db.QueryRow(`SELECT data_type, is_nullable FROM information_schema.columns
			WHERE table_schema = 'public' AND table_name = $1 AND column_name = 'org_id'`, name).Scan(&typ, &nullable)
		switch {
		case err == sql.ErrNoRows:
			problems = append(problems, fmt.Sprintf("%s has no org_id", name))
		case err != nil:
			return nil, err
		case typ != "uuid" || nullable != "NO":
			problems = append(problems, fmt.Sprintf("%s.org_id is %s, nullable=%s; want uuid NOT NULL", name, typ, nullable))
		}
	}

	idx, err := db.Query(`SELECT c.relname, ic.relname, pg_get_indexdef(i.indexrelid)
		FROM pg_index i
		JOIN pg_class c ON c.oid = i.indrelid
		JOIN pg_class ic ON ic.oid = i.indexrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'public' AND i.indisunique AND NOT i.indisprimary ORDER BY 1, 2`)
	if err != nil {
		return nil, err
	}
	defer idx.Close()
	for idx.Next() {
		var table, index, def string
		if err := idx.Scan(&table, &index, &def); err != nil {
			return nil, err
		}
		if !slices.Contains(owned, table) {
			continue
		}
		m := firstIndexColumn.FindStringSubmatch(def)
		first := ""
		if m != nil {
			first = strings.TrimSpace(m[1])
		}
		// A secret is looked up before the org is known (the secret decides
		// the org), so a unique index on a token hash alone is allowed.
		if first == "org_id" || strings.HasSuffix(def, "(token_hash)") {
			continue
		}
		problems = append(problems, fmt.Sprintf("unique index %s on %s does not start with org_id: %s", index, table, def))
	}
	return problems, idx.Err()
}

func TestEveryTableIsOwnedByAnOrgOrIsGlobal(t *testing.T) {
	db := testutil.NewDB(t)
	problems, err := tenancyProblems(db, ownedTables, globalTables)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range problems {
		t.Error(p)
	}
}

// The check above must be able to fail, or it protects nothing.
func TestTenancyCheckCanFail(t *testing.T) {
	db := testutil.NewDB(t)
	for _, q := range []string{
		`CREATE TABLE stray (id uuid PRIMARY KEY)`,
		`CREATE TABLE sloppy (id uuid PRIMARY KEY, org_id uuid, name text UNIQUE)`,
		`CREATE TABLE tidy (id uuid PRIMARY KEY, org_id uuid NOT NULL, name text, UNIQUE (org_id, name))`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	problems, err := tenancyProblems(db, []string{"sloppy", "tidy", "missing"}, append(slices.Clone(globalTables), "clients", "projects", "invoices", "invoice_lines", "time_entries", "payments", "categories", "vendors", "recurring_rules", "expenses", "receipts", "recurring_runs", "trips", "mileage_rates", "other_income", "business_settings", "api_tokens", "sessions", "invites", "oauth_grants", "oauth_tokens"))
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(problems, "\n")
	for _, want := range []string{
		"table stray is neither owned nor global",
		"sloppy.org_id is uuid, nullable=YES",
		"unique index sloppy_name_key on sloppy does not start with org_id",
		"table missing does not exist",
		"missing has no org_id",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("missing problem %q in:\n%s", want, all)
		}
	}
	if strings.Contains(all, "tidy") {
		t.Errorf("a correct table was flagged:\n%s", all)
	}
}

func mustOne(t *testing.T, db *sql.DB, q string, args ...any) string {
	t.Helper()
	var id string
	if err := db.QueryRow(q, args...).Scan(&id); err != nil {
		t.Fatalf("%s: %v", strings.Join(strings.Fields(q), " "), err)
	}
	return id
}

func newOrg(t *testing.T, db *sql.DB, name string) string {
	t.Helper()
	return mustOne(t, db, `INSERT INTO orgs (name) VALUES ($1) RETURNING id`, name)
}

func newUser(t *testing.T, db *sql.DB, email string) string {
	t.Helper()
	return mustOne(t, db, `INSERT INTO users (email, password_hash) VALUES ($1, 'unused') RETURNING id`, email)
}

func TestMembershipsAreOneRolePerUserPerOrg(t *testing.T) {
	db := testutil.NewDB(t)
	org, other, user := newOrg(t, db, "Test Org"), newOrg(t, db, "Second Org"), newUser(t, db, "m@example.test")
	if _, err := db.Exec(`INSERT INTO memberships (user_id, org_id, role) VALUES ($1, $2, 'owner')`, user, org); err != nil {
		t.Fatalf("a valid membership was refused: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO memberships (user_id, org_id, role) VALUES ($1, $2, 'member')`, user, org); err == nil {
		t.Error("the same user and org twice was accepted")
	}
	if _, err := db.Exec(`INSERT INTO memberships (user_id, org_id, role) VALUES ($1, $2, 'boss')`, user, other); err == nil {
		t.Error("an unknown role was accepted")
	}
	// Many orgs per user is allowed.
	if _, err := db.Exec(`INSERT INTO memberships (user_id, org_id, role) VALUES ($1, $2, 'member')`, user, other); err != nil {
		t.Errorf("a user in two orgs was refused: %v", err)
	}
}

// What used to be global is now per org: the business profile and its invoice
// counter, invoice numbers, mileage rates and imported ids.
func TestWhatWasGlobalIsNowPerOrg(t *testing.T) {
	db := testutil.NewDB(t)
	a, b := newOrg(t, db, "A"), newOrg(t, db, "B")
	if _, err := db.Exec(`DELETE FROM business_settings`); err != nil {
		t.Fatal(err)
	}
	// The invoice case needs a client in each org.
	for _, org := range []string{a, b} {
		mustOne(t, db, `INSERT INTO clients (org_id, name) VALUES ($1, 'Client') RETURNING id`, org)
	}

	for name, c := range map[string]struct {
		q    string
		args func(org string) []any
	}{
		"business profile":  {`INSERT INTO business_settings (org_id, name) VALUES ($1, 'Biz')`, func(o string) []any { return []any{o} }},
		"mileage rate date": {`INSERT INTO mileage_rates (org_id, effective_from, cents_per_mile) VALUES ($1, '2026-01-01', 70)`, func(o string) []any { return []any{o} }},
		"imported client":   {`INSERT INTO clients (org_id, name, source, external_id) VALUES ($1, 'X', 'import', '7')`, func(o string) []any { return []any{o} }},
		"invoice number": {`INSERT INTO invoices (org_id, client_id, number, issued_on, due_on)
			SELECT $1, id, '1001', '2026-01-01', '2026-01-31' FROM clients WHERE org_id = $1 AND name = 'Client'`, func(o string) []any { return []any{o} }},
	} {
		for _, org := range []string{a, b} {
			if _, err := db.Exec(c.q, c.args(org)...); err != nil {
				t.Errorf("%s: org could not have its own: %v", name, err)
			}
		}
		if _, err := db.Exec(c.q, c.args(a)...); err == nil {
			t.Errorf("%s: the same org got a duplicate", name)
		}
	}
}

// The running timer is one per user per org.
func TestOneRunningTimerPerUserPerOrg(t *testing.T) {
	db := testutil.NewDB(t)
	a, b := newOrg(t, db, "A"), newOrg(t, db, "B")
	u1, u2 := newUser(t, db, "u1@example.test"), newUser(t, db, "u2@example.test")
	client := map[string]string{
		a: mustOne(t, db, `INSERT INTO clients (org_id, name) VALUES ($1, 'C') RETURNING id`, a),
		b: mustOne(t, db, `INSERT INTO clients (org_id, name) VALUES ($1, 'C') RETURNING id`, b),
	}
	start := func(org, user string) error {
		_, err := db.Exec(`INSERT INTO time_entries (org_id, user_id, client_id, work_date, started_at)
			VALUES ($1, $2, $3, '2026-01-01', now())`, org, user, client[org])
		return err
	}
	if err := start(a, u1); err != nil {
		t.Fatalf("first timer: %v", err)
	}
	if err := start(a, u2); err != nil {
		t.Errorf("a second user's timer in the same org was refused: %v", err)
	}
	if err := start(b, u1); err != nil {
		t.Errorf("the same user's timer in another org was refused: %v", err)
	}
	if err := start(a, u1); err == nil {
		t.Error("two running timers for one user in one org were accepted")
	}
}

// A row may only point at a parent in its own org. The plain foreign key would
// accept another org's id, so this needs composite keys on (id, org_id).
func TestARowCannotPointAtAnotherOrgsRow(t *testing.T) {
	db := testutil.NewDB(t)
	a, b := newOrg(t, db, "A"), newOrg(t, db, "B")
	user := newUser(t, db, "u@example.test")
	parents := func(org string) map[string]string {
		p := map[string]string{"org": org}
		p["client"] = mustOne(t, db, `INSERT INTO clients (org_id, name) VALUES ($1, 'C') RETURNING id`, org)
		p["invoice"] = mustOne(t, db, `INSERT INTO invoices (org_id, client_id, number, issued_on, due_on)
			VALUES ($1, $2, 'N-' || $1::uuid::text, '2026-01-01', '2026-01-31') RETURNING id`, org, p["client"])
		p["category"] = mustOne(t, db, `INSERT INTO categories (org_id, name) VALUES ($1, 'Cat') RETURNING id`, org)
		p["vendor"] = mustOne(t, db, `INSERT INTO vendors (org_id, name) VALUES ($1, 'Ven') RETURNING id`, org)
		p["expense"] = mustOne(t, db, `INSERT INTO expenses (org_id, spent_on, amount_cents) VALUES ($1, '2026-01-01', 100) RETURNING id`, org)
		p["rule"] = mustOne(t, db, `INSERT INTO recurring_rules (org_id, amount_cents, frequency, anchor_date, next_on)
			VALUES ($1, 100, 'monthly', '2026-01-01', '2026-02-01') RETURNING id`, org)
		return p
	}
	pa, pb := parents(a), parents(b)

	// Each statement is written for org A as the child's org; $2 is the parent.
	for name, c := range map[string]struct{ parent, q string }{
		"project -> client":          {"client", `INSERT INTO projects (org_id, client_id, name) VALUES ($1, $2, 'P')`},
		"invoice -> client":          {"client", `INSERT INTO invoices (org_id, client_id, number, issued_on, due_on) VALUES ($1, $2, 'X-1', '2026-01-01', '2026-01-31')`},
		"invoice line -> invoice":    {"invoice", `INSERT INTO invoice_lines (org_id, invoice_id, unit_cents, amount_cents) VALUES ($1, $2, 1, 1)`},
		"time entry -> client":       {"client", `INSERT INTO time_entries (org_id, user_id, client_id, work_date) VALUES ($1, '` + user + `', $2, '2026-01-01')`},
		"payment -> invoice":         {"invoice", `INSERT INTO payments (org_id, invoice_id, amount_cents, paid_on) VALUES ($1, $2, 1, '2026-01-01')`},
		"expense -> client":          {"client", `INSERT INTO expenses (org_id, spent_on, amount_cents, client_id) VALUES ($1, '2026-01-01', 1, $2)`},
		"expense -> category":        {"category", `INSERT INTO expenses (org_id, spent_on, amount_cents, category_id) VALUES ($1, '2026-01-01', 1, $2)`},
		"expense -> vendor":          {"vendor", `INSERT INTO expenses (org_id, spent_on, amount_cents, vendor_id) VALUES ($1, '2026-01-01', 1, $2)`},
		"receipt -> expense":         {"expense", `INSERT INTO receipts (org_id, expense_id, filename, content_type, bytes) VALUES ($1, $2, 'f', 'text/plain', 'x')`},
		"recurring rule -> category": {"category", `INSERT INTO recurring_rules (org_id, category_id, amount_cents, frequency, anchor_date, next_on) VALUES ($1, $2, 1, 'monthly', '2026-01-01', '2026-02-01')`},
		"recurring rule -> vendor":   {"vendor", `INSERT INTO recurring_rules (org_id, vendor_id, amount_cents, frequency, anchor_date, next_on) VALUES ($1, $2, 1, 'monthly', '2026-01-01', '2026-02-01')`},
		"recurring run -> rule":      {"rule", `INSERT INTO recurring_runs (org_id, rule_id, occurs_on) VALUES ($1, $2, '2026-03-01')`},
		"trip -> client":             {"client", `INSERT INTO trips (org_id, driven_on, miles, client_id) VALUES ($1, '2026-01-01', 5, $2)`},
	} {
		// The same statement against the org's own parent works, so a refusal
		// below is about the org and not about a bad statement.
		if _, err := db.Exec(c.q, a, pa[c.parent]); err != nil {
			t.Errorf("%s: own parent refused: %v", name, err)
		}
		if _, err := db.Exec(c.q, a, pb[c.parent]); err == nil {
			t.Errorf("%s: a row in org A now points at org B's %s", name, c.parent)
		}
	}
}
