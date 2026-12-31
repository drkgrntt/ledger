// Package database opens the Postgres pool and keeps the schema current.
package database

import (
	"context"
	"database/sql"
	"embed"

	"github.com/drkgrntt/appkit/db"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Config is the connection settings.
type Config = db.Config

// ConfigFromEnv reads the DB_* variables.
func ConfigFromEnv() Config { return db.ConfigFromEnv() }

// Open connects, checks the connection and applies pending migrations.
func Open(ctx context.Context, dsn string) (*sql.DB, error) {
	return db.Open(ctx, dsn, migrationsFS)
}

// MigrateTo moves the schema up or down to version. Open already brings it to
// the latest; this is for tests of a migration's data and rollback.
func MigrateTo(ctx context.Context, conn *sql.DB, version int64) error {
	return db.MigrateTo(ctx, conn, migrationsFS, version)
}
