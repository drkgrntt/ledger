package backup

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"ledger/internal/database"
)

var now = time.Date(2026, 12, 19, 9, 0, 0, 0, time.UTC)

func ago(years, months, days int) string { return keyFor(now.AddDate(-years, -months, -days)) }

func TestExpired(t *testing.T) {
	at := func(y int, m time.Month, d int) string { return keyFor(time.Date(y, m, d, 9, 0, 0, 0, time.UTC)) }
	keys := []string{
		ago(0, 0, 1), ago(0, 0, 2), ago(0, 0, 29), // daily
		at(2026, 9, 7), at(2026, 9, 9), // same ISO week
		at(2026, 9, 14),                 // the next week
		at(2026, 3, 2), at(2026, 3, 30), // same month, past 6 months
		at(2020, 5, 1), at(2020, 5, 20), // same month, 6 years old
		ago(7, 0, 1), ago(9, 0, 0), // past 7 years
		"backups/other.sql", "ledger-20100101-000000.dump", "backups/ledger-20100101-000000.dump.bak",
		"backups/ledger-99999999-999999.dump",
	}
	got := expired(keys, now)
	slices.Sort(got)
	want := []string{at(2026, 9, 7), at(2026, 3, 2), at(2020, 5, 1), ago(7, 0, 1), ago(9, 0, 0)}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("expired:\n got %v\nwant %v", got, want)
	}
}

func TestExpiredKeepsTheNewest(t *testing.T) {
	if got := expired([]string{ago(10, 0, 0), ago(11, 0, 0)}, now); !slices.Equal(got, []string{ago(11, 0, 0)}) {
		t.Errorf("got %v", got)
	}
	if got := expired([]string{ago(10, 0, 0)}, now); len(got) != 0 {
		t.Errorf("got %v", got)
	}
}

// Running nightly for years must leave the thinned history, not eat it.
func TestExpiredOverTime(t *testing.T) {
	var keys []string
	start := time.Date(2020, 1, 1, 9, 0, 0, 0, time.UTC)
	end := start.AddDate(9, 0, 0)
	for d := start; d.Before(end); d = d.AddDate(0, 0, 1) {
		keys = append(keys, keyFor(d))
		gone := expired(keys, d)
		keys = slices.DeleteFunc(keys, func(k string) bool { return slices.Contains(gone, k) })
	}
	// 30 daily, about 22 weekly and about 78 monthly.
	if len(keys) < 120 || len(keys) > 140 {
		t.Errorf("kept %d", len(keys))
	}
	months := map[string]bool{}
	for _, k := range keys {
		months[k[len("backups/ledger-"):][:6]] = true
	}
	last := end.AddDate(0, 0, -1)
	for m := last.AddDate(-7, 1, 0); m.Before(last); m = m.AddDate(0, 1, -m.Day()+1) {
		if !months[m.Format("200601")] {
			t.Errorf("no backup for %s", m.Format("2006-01"))
		}
	}
}

type fakeStore struct {
	keys          []string
	uploaded      map[string]string
	upErr, delErr error
	deleted       []string
}

func (f *fakeStore) Upload(_ context.Context, key string, body io.ReadSeeker) error {
	if f.upErr != nil {
		return f.upErr
	}
	b, err := io.ReadAll(body)
	f.uploaded = map[string]string{key: string(b)}
	f.keys = append(f.keys, key)
	return err
}

func (f *fakeStore) List(context.Context, string) ([]string, error) { return f.keys, nil }

func (f *fakeStore) Delete(_ context.Context, key string) error {
	f.deleted = append(f.deleted, key)
	return f.delErr
}

func TestRun(t *testing.T) {
	boom := errors.New("boom")
	old := ago(8, 0, 0)
	for name, c := range map[string]struct {
		dumpErr, upErr, delErr error
		empty                  bool
		step                   string
		deleted                int
	}{
		"success":      {deleted: 1},
		"dump fails":   {dumpErr: boom, step: "database dump"},
		"empty dump":   {empty: true, step: "upload"},
		"upload fails": {upErr: boom, step: "upload"},
		"prune fails":  {delErr: boom, step: "removing old backups", deleted: 1},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeStore{keys: []string{old}, upErr: c.upErr, delErr: c.delErr}
			var dir string
			err := Run(context.Background(), f, func(_ context.Context, path string) error {
				dir = filepath.Dir(path)
				if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0o700 {
					t.Errorf("directory is not private: %v %v", info, err)
				}
				data := "dump"
				if c.empty {
					data = ""
				}
				if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
					return err
				}
				return c.dumpErr
			}, now)
			var step *StepError
			switch {
			case c.step == "" && err != nil:
				t.Fatal(err)
			case c.step != "" && (!errors.As(err, &step) || step.Step != c.step):
				t.Fatalf("err = %v, want step %q", err, c.step)
			}
			if len(f.deleted) != c.deleted {
				t.Errorf("deleted %v", f.deleted)
			}
			if c.step == "" && f.uploaded["backups/ledger-20261219-090000.dump"] != "dump" {
				t.Errorf("uploaded %v", f.uploaded)
			}
			if _, err := os.Stat(dir); !os.IsNotExist(err) {
				t.Error("temporary directory still exists")
			}
		})
	}
}

// A stand-in pg_dump records how it was called.
func TestPgDumpKeepsThePasswordOffTheCommandLine(t *testing.T) {
	bin, out := t.TempDir(), filepath.Join(t.TempDir(), "out")
	script := "#!/bin/sh\necho \"args: $*\" > " + out + "\necho \"pw: $PGPASSWORD\" >> " + out + "\n"
	if err := os.WriteFile(filepath.Join(bin, "pg_dump"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	db := database.Config{Host: "h", Port: "5", Database: "d", Username: "u", Password: "s3cret"}
	if err := PgDump(db)(context.Background(), "/x/y.dump"); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	args, pw, _ := strings.Cut(string(b), "\n")
	if strings.Contains(args, "s3cret") || !strings.Contains(args, "--format=custom") || pw != "pw: s3cret\n" {
		t.Errorf("%s", b)
	}
}

func TestR2(t *testing.T) {
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		calls = append(calls, r.Method+" "+r.URL.Path+" "+string(body))
		if r.Method == "GET" {
			w.Header().Set("Content-Type", "application/xml")
			more, key := "true", "backups/a"
			if r.URL.Query().Get("continuation-token") != "" {
				more, key = "false", "backups/b"
			}
			_, _ = w.Write([]byte(`<ListBucketResult><IsTruncated>` + more + `</IsTruncated><NextContinuationToken>n</NextContinuationToken><Contents><Key>` + key + `</Key></Contents></ListBucketResult>`))
		}
	}))
	defer srv.Close()
	s := newR2(srv.URL, "id", "secret", "bkt")
	ctx := context.Background()

	if err := s.Upload(ctx, "backups/x", strings.NewReader("data")); err != nil {
		t.Fatal(err)
	}
	keys, err := s.List(ctx, "backups/")
	if err != nil || !slices.Equal(keys, []string{"backups/a", "backups/b"}) {
		t.Fatalf("list: %v %v", keys, err)
	}
	if err := s.Delete(ctx, "backups/x"); err != nil {
		t.Fatal(err)
	}
	if calls[0] != "PUT /bkt/backups/x data" || calls[len(calls)-1] != "DELETE /bkt/backups/x " {
		t.Errorf("calls: %q", calls)
	}
}

func TestR2FromEnv(t *testing.T) {
	for _, n := range []string{"R2_ACCOUNT_ID", "R2_ACCESS_KEY_ID", "R2_SECRET_ACCESS_KEY", "R2_BUCKET"} {
		t.Setenv(n, "x")
	}
	if _, err := R2FromEnv(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("R2_BUCKET", "")
	if _, err := R2FromEnv(); err == nil || !strings.Contains(err.Error(), "R2_BUCKET") {
		t.Errorf("err = %v", err)
	}
}
