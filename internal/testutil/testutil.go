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

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"ledger/internal/database"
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
