// Package testutil gives tests a real, migrated Postgres.
package testutil

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"ledger/internal/database"
	"ledger/internal/orgctx"
)

const template = "ledger_template"

var (
	once    sync.Once
	config  database.Config
	admin   *sql.DB
	initErr error
	count   atomic.Int64
	// Postgres refuses to copy a template that another copy is reading on some
	// versions, so creation is serialized.
	createMu sync.Mutex
)

// NewDB returns a fresh migrated database, dropped when the test ends. Each
// test binary starts its own container, so packages can run in parallel; the
// container is removed by testcontainers' reaper when the binary exits.
func NewDB(t testing.TB) *sql.DB {
	t.Helper()
	once.Do(start)
	if initErr != nil {
		t.Fatalf("start postgres: %v", initErr)
	}

	name := fmt.Sprintf("test_%d", count.Add(1))
	createMu.Lock()
	_, err := admin.Exec("CREATE DATABASE " + name + " TEMPLATE " + template)
	createMu.Unlock()
	if err != nil {
		t.Fatalf("create test database: %v", err)
	}

	c := config
	c.Database = name
	db, err := sql.Open("pgx", c.DSN())
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(func() {
		db.Close()
		if _, err := admin.Exec("DROP DATABASE IF EXISTS " + name + " WITH (FORCE)"); err != nil {
			t.Logf("drop test database: %v", err)
		}
	})
	return db
}

func start() {
	initErr = func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()

		ctr, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
			ContainerRequest: testcontainers.ContainerRequest{
				Image:        "postgres:13-alpine", // matches production
				ExposedPorts: []string{"5432/tcp"},
				Env:          map[string]string{"POSTGRES_PASSWORD": "test"},
				Cmd:          []string{"postgres", "-c", "fsync=off"},
				// The image restarts once during init, hence two occurrences.
				WaitingFor: wait.ForAll(
					wait.ForLog("database system is ready to accept connections").WithOccurrence(2),
					wait.ForListeningPort("5432/tcp"),
				),
			},
			Started: true,
		})
		if err != nil {
			return err
		}
		host, err := ctr.Host(ctx)
		if err != nil {
			return err
		}
		port, err := ctr.MappedPort(ctx, "5432/tcp")
		if err != nil {
			return err
		}
		config = database.Config{Host: host, Port: port.Port(), Database: "postgres", Username: "postgres", Password: "test"}

		if admin, err = sql.Open("pgx", config.DSN()); err != nil {
			return err
		}
		if _, err := admin.ExecContext(ctx, "CREATE DATABASE "+template); err != nil {
			return err
		}
		c := config
		c.Database = template
		db, err := database.Open(ctx, c.DSN())
		if err != nil {
			return err
		}
		// A template with open connections cannot be copied.
		return db.Close()
	}()
}

// OrgContext makes an org with its business profile and one owner, and returns
// a context that works in it as that owner, for tests of the domain packages,
// which refuse to run without one.
func OrgContext(t testing.TB, db *sql.DB) context.Context {
	t.Helper()
	var org, user uuid.UUID
	if err := db.QueryRow(`INSERT INTO orgs (name) VALUES ('Test Org') RETURNING id`).Scan(&org); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO business_settings (org_id) VALUES ($1)`, org); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`INSERT INTO users (email, password_hash) VALUES ('owner@test.co', 'x') RETURNING id`).Scan(&user); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO memberships (user_id, org_id, role) VALUES ($1, $2, 'owner')`, user, org); err != nil {
		t.Fatal(err)
	}
	DefaultToOrg(t, db, org, user)
	return orgctx.WithUser(orgctx.With(context.Background(), org), user)
}

// ownedTables are the tables with an org_id column.
var ownedTables = []string{"clients", "projects", "invoices", "invoice_lines", "time_entries", "payments",
	"categories", "vendors", "recurring_rules", "expenses", "receipts", "recurring_runs", "trips",
	"mileage_rates", "other_income", "api_tokens", "sessions"}

// DefaultToOrg lets a test's own seed SQL leave out org_id (and the person on
// time entries): this test database has one org, so the column defaults to it.
// Only OrgContext does this. The tenancy tests make their own orgs and so still
// see the NOT NULL columns, and the SQL lint covers the application's queries.
func DefaultToOrg(t testing.TB, db *sql.DB, org, user uuid.UUID) {
	t.Helper()
	for _, table := range ownedTables {
		if _, err := db.Exec(fmt.Sprintf(`ALTER TABLE %s ALTER COLUMN org_id SET DEFAULT '%s'`, table, org)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(fmt.Sprintf(`ALTER TABLE time_entries ALTER COLUMN user_id SET DEFAULT '%s'`, user)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(fmt.Sprintf(`ALTER TABLE business_settings ALTER COLUMN org_id SET DEFAULT '%s'`, org)); err != nil {
		t.Fatal(err)
	}
}

// ContextOf returns a context that works in the one org OrgContext made in db,
// as its owner, for helpers that only hold the database.
func ContextOf(t testing.TB, db *sql.DB) context.Context {
	t.Helper()
	var org, user uuid.UUID
	if err := db.QueryRow(`SELECT o.id, m.user_id FROM orgs o JOIN memberships m ON m.org_id = o.id
		ORDER BY o.created_at, o.id LIMIT 1`).Scan(&org, &user); err != nil {
		t.Fatal(err)
	}
	return orgctx.WithUser(orgctx.With(context.Background(), org), user)
}
