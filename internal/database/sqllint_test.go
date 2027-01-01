package database_test

import (
	"regexp"
	"testing"

	"github.com/drkgrntt/appkit/sqllint"
)

// Rule 2 of the tenancy rules: every SQL statement that touches an owned table
// filters or inserts org_id. The scan itself is appkit's sqllint; this file says
// what this app owns.

var rules = sqllint.Rules{
	Tables: []string{"clients", "projects", "invoices", "invoice_lines", "time_entries", "payments", "categories", "vendors", "recurring_rules", "expenses", "receipts", "recurring_runs", "trips", "mileage_rates", "other_income", "business_settings", "api_tokens", "sessions", "invites", "oauth_grants", "oauth_tokens", "usage_counts"},
	// A quoted table name put in at run time.
	Dynamic: regexp.MustCompile(`(?i)\bFROM\s+"`),
}

func sqlProblem(sql string) string {
	if why := rules.DynamicProblem("", sql); why != "" {
		return why
	}
	return rules.Problem(sql)
}

func TestEverySQLStatementFiltersByOrg(t *testing.T) {
	rules.Scan(t, 100, "../../internal", "../../cmd")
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
