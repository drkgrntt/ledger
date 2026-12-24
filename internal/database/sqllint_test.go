package database_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// Rule 2 of the tenancy rules: every SQL statement that touches an owned table
// filters or inserts org_id. This scans the SQL string literals in the Go code.
// It cannot see SQL built from pieces at run time, so a statement assembled
// that way needs its own cross-tenant test.

var (
	ownedRef = regexp.MustCompile(`(?is)\b(FROM|JOIN|UPDATE|INTO)\s+(clients|projects|invoices|invoice_lines|time_entries|payments|categories|vendors|recurring_rules|expenses|receipts|recurring_runs|trips|mileage_rates|other_income|business_settings|api_tokens|sessions)\b`)
	// insertCols matches the column list of an INSERT, to check org_id is in it.
	insertCols = regexp.MustCompile(`(?is)\bINSERT\s+INTO\s+(clients|projects|invoices|invoice_lines|time_entries|payments|categories|vendors|recurring_rules|expenses|receipts|recurring_runs|trips|mileage_rates|other_income|business_settings|api_tokens|sessions)\s*\(([^)]*)\)`)
	orgFilter  = regexp.MustCompile(`(?i)\borg_id\s*=`)
	// A row found by its secret hash decides the org, so it cannot be filtered
	// by an org it does not know yet.
	// A table name put into the SQL at run time cannot be checked here, so it
	// fails until someone scopes it and names the exception on purpose.
	dynamicTable = regexp.MustCompile(`(?i)\bFROM\s+"`)
	bySecret     = regexp.MustCompile(`(?is)\bWHERE\b[^;]*\b(previous_)?token_hash\s*=\s*\$`)
)

// sqlProblem explains why one literal breaks the rule, or returns "".
func sqlProblem(sql string) string {
	if dynamicTable.MatchString(sql) {
		return "builds a table name at run time; scope it by org and add a cross-tenant test"
	}
	refs := ownedRef.FindAllStringSubmatch(sql, -1)
	if len(refs) == 0 {
		return ""
	}
	var reads int
	for _, r := range refs {
		if !strings.EqualFold(r[1], "INTO") {
			reads++
		}
	}
	for _, m := range insertCols.FindAllStringSubmatch(sql, -1) {
		if !regexp.MustCompile(`(?i)\borg_id\b`).MatchString(m[2]) {
			return "INSERT into " + m[1] + " does not set org_id"
		}
	}
	if reads == 0 || bySecret.MatchString(sql) {
		return ""
	}
	if got := len(orgFilter.FindAllString(sql, -1)); got < reads {
		return "reads or changes an owned table " + plural(reads) + " but filters org_id " + plural(got)
	}
	return ""
}

func plural(n int) string { return strconv.Itoa(n) + " time(s)" }

func TestEverySQLStatementFiltersByOrg(t *testing.T) {
	var checked int
	fset := token.NewFileSet()
	for _, root := range []string{"../../internal", "../../cmd"} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			file, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				return err
			}
			ast.Inspect(file, func(n ast.Node) bool {
				lit, ok := n.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					return true
				}
				sql, err := strconv.Unquote(lit.Value)
				if err != nil || (!ownedRef.MatchString(sql) && !dynamicTable.MatchString(sql)) {
					return true
				}
				checked++
				if why := sqlProblem(sql); why != "" {
					t.Errorf("%s: %s:\n%s", fset.Position(lit.Pos()), why, strings.TrimSpace(sql))
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	// A scan that finds almost nothing is broken, not clean.
	if checked < 100 {
		t.Errorf("only %d SQL statements on owned tables were found", checked)
	}
}

// The lint must be able to fail, or it protects nothing.
func TestSQLLintCanFail(t *testing.T) {
	bad := map[string]string{
		"unfiltered read":      `SELECT id FROM clients WHERE id = $1`,
		"unfiltered update":    `UPDATE invoices SET status = $2 WHERE id = $1`,
		"unfiltered delete":    `DELETE FROM expenses WHERE id = $1`,
		"insert without org":   `INSERT INTO vendors (name) VALUES ($1)`,
		"join missing a side":  `SELECT i.id FROM invoices i JOIN clients c ON c.id = i.client_id WHERE i.org_id = $1`,
		"one of three subsels": `t.client_id IN (SELECT id FROM clients WHERE org_id = $2) OR t.project_id IN (SELECT id FROM projects WHERE client_id = $1)`,
		"run-time table name":  "SELECT a FROM \"" + "x",
		"org only selected":    `SELECT org_id, id FROM clients WHERE id = $1`,
	}
	for name, q := range bad {
		if sqlProblem(q) == "" {
			t.Errorf("%s was not flagged: %s", name, q)
		}
	}
	good := map[string]string{
		"filtered read":   `SELECT id FROM clients WHERE id = $1 AND org_id = $2`,
		"insert with org": `INSERT INTO vendors (org_id, name) VALUES ($1, $2)`,
		"join both sides": `SELECT i.id FROM invoices i JOIN clients c ON c.id = i.client_id AND c.org_id = i.org_id WHERE i.org_id = $1`,
		"by secret":       `SELECT user_id FROM sessions WHERE token_hash = $1`,
		"other table":     `SELECT id FROM users WHERE email = $1`,
	}
	for name, q := range good {
		if why := sqlProblem(q); why != "" {
			t.Errorf("%s was flagged: %s (%s)", name, why, q)
		}
	}
}
