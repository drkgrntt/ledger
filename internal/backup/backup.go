// Package backup dumps the database, stores it off the machine and thins old
// copies.
package backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"ledger/internal/database"
)

// Store is where backups are kept.
type Store interface {
	Upload(ctx context.Context, key string, body io.ReadSeeker) error
	List(ctx context.Context, prefix string) ([]string, error)
	Delete(ctx context.Context, key string) error
}

// DumpFunc writes a dump of the database to path.
type DumpFunc func(ctx context.Context, path string) error

const (
	prefix     = "backups/"
	timeFormat = "20060102-150405"
)

// keyPattern matches only names this package makes; nothing else is deleted.
var keyPattern = regexp.MustCompile(`^backups/ledger-(\d{8}-\d{6})\.dump$`)

func keyFor(t time.Time) string { return prefix + "ledger-" + t.UTC().Format(timeFormat) + ".dump" }

// StepError says which stage failed.
type StepError struct {
	Step string
	Err  error
}

func (e *StepError) Error() string { return "backup " + e.Step + ": " + e.Err.Error() }
func (e *StepError) Unwrap() error { return e.Err }

// Run makes a dump, uploads it and then removes what retention no longer
// keeps. Nothing is removed unless the upload worked.
func Run(ctx context.Context, store Store, dump DumpFunc, now time.Time) error {
	// MkdirTemp is private to this user (0700). The dump holds everything.
	dir, err := os.MkdirTemp("", "ledger-backup-")
	if err != nil {
		return &StepError{"temporary directory", err}
	}
	defer func() {
		if err := os.RemoveAll(dir); err != nil {
			slog.Error("remove backup directory", "dir", dir, "error", err)
		}
	}()

	path := filepath.Join(dir, "ledger.dump")
	if err := dump(ctx, path); err != nil {
		return &StepError{"database dump", err}
	}
	if err := upload(ctx, store, path, keyFor(now)); err != nil {
		return &StepError{"upload", err}
	}
	if err := prune(ctx, store, now); err != nil {
		return &StepError{"removing old backups", err}
	}
	return nil
}

func upload(ctx context.Context, store Store, path, key string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if info.Size() == 0 {
		return errors.New("the dump is empty")
	}
	return store.Upload(ctx, key, f)
}

func prune(ctx context.Context, store Store, now time.Time) error {
	keys, err := store.List(ctx, prefix)
	if err != nil {
		return fmt.Errorf("list: %w", err)
	}
	for _, key := range expired(keys, now) {
		if err := store.Delete(ctx, key); err != nil {
			return fmt.Errorf("delete %s: %w", key, err)
		}
		slog.Info("removed old backup", "key", key)
	}
	return nil
}

// expired returns the keys retention drops: everything is kept for 30 days,
// then the newest of each week to 6 months, then the newest of each month to
// 7 years. The newest backup and keys that are not ours are never returned.
func expired(keys []string, now time.Time) []string {
	type object struct {
		key string
		at  time.Time
	}
	var all []object
	for _, key := range keys {
		m := keyPattern.FindStringSubmatch(key)
		if m == nil {
			continue
		}
		at, err := time.Parse(timeFormat, m[1])
		if err != nil {
			continue
		}
		all = append(all, object{key, at})
	}
	slices.SortFunc(all, func(a, b object) int {
		if c := b.at.Compare(a.at); c != 0 {
			return c
		}
		return strings.Compare(b.key, a.key)
	})

	daily := now.AddDate(0, 0, -30)
	weekly := now.AddDate(0, -6, 0)
	monthly := now.AddDate(-7, 0, 0)
	seen := map[string]bool{}
	var out []string
	for i, o := range all { // newest first, so the first in a bucket is kept
		var bucket string
		switch {
		case i == 0 || o.at.After(daily):
			continue
		case o.at.After(weekly):
			y, w := o.at.ISOWeek()
			bucket = fmt.Sprintf("w%d-%d", y, w)
		case o.at.After(monthly):
			bucket = o.at.Format("m2006-01")
		default:
			out = append(out, o.key)
			continue
		}
		if seen[bucket] {
			out = append(out, o.key)
		}
		seen[bucket] = true
	}
	return out
}

// PgDump dumps db in pg_dump's custom format. The password goes through the
// environment, not the command line, where any local user could read it.
func PgDump(db database.Config) DumpFunc {
	return func(ctx context.Context, path string) error {
		cmd := exec.CommandContext(ctx, "pg_dump", "--format=custom", "--no-password",
			"--host="+db.Host, "--port="+db.Port, "--username="+db.Username,
			"--file="+path, "--dbname="+db.Database)
		cmd.Env = append(os.Environ(), "PGPASSWORD="+db.Password, "PGSSLMODE=disable")
		var stderr strings.Builder
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("pg_dump: %w: %s", err, strings.TrimSpace(stderr.String()))
		}
		return nil
	}
}
