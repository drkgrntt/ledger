package database_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// `demo-reset.sh install` edits the crontab, so a failure to read it must never
// be taken for an empty one. Everything here is fake: a copy of the script, its
// own .env, and stand-ins for psql and crontab.
func TestDemoResetInstallKeepsTheCrontab(t *testing.T) {
	script, err := os.ReadFile("../../scripts/demo-reset.sh")
	if err != nil {
		t.Fatal(err)
	}
	run := func(t *testing.T, list string) (table string, failed bool) {
		t.Helper()
		dir := t.TempDir()
		write := func(name, body string) {
			t.Helper()
			path := filepath.Join(dir, name)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		write("scripts/demo-reset.sh", string(script))
		write(".env", "DB_HOST=unused\n")
		write("table", "0 1 * * * keep-me\n")
		write("bin/psql", "#!/bin/sh\nexit 0\n")
		write("bin/crontab", "#!/bin/sh\nif [ \"$1\" = -l ]; then\n"+list+"\nfi\ncat > '"+dir+"/table'\n")
		cmd := exec.Command("/bin/sh", filepath.Join(dir, "scripts/demo-reset.sh"), "install")
		cmd.Env = []string{"PATH=" + filepath.Join(dir, "bin") + ":/usr/bin:/bin", "HOME=" + dir}
		out, err := cmd.CombinedOutput()
		t.Logf("%s", out)
		after, rerr := os.ReadFile(filepath.Join(dir, "table"))
		if rerr != nil {
			t.Fatal(rerr)
		}
		return string(after), err != nil
	}

	t.Run("unreadable", func(t *testing.T) {
		got, failed := run(t, "echo 'crontabs/me: Permission denied' >&2; exit 1")
		if !failed || got != "0 1 * * * keep-me\n" {
			t.Errorf("failed=%v crontab=%q, want a failure and the crontab untouched", failed, got)
		}
	})
	t.Run("none yet", func(t *testing.T) {
		got, failed := run(t, "echo 'no crontab for me' >&2; exit 1")
		if failed || !strings.Contains(got, "demo-reset.sh") || strings.Count(got, "\n") != 1 {
			t.Errorf("failed=%v crontab=%q, want only the new line", failed, got)
		}
	})
	t.Run("existing", func(t *testing.T) {
		got, failed := run(t, "echo '0 1 * * * keep-me'; echo 'a warning' >&2; exit 0")
		if failed || !strings.HasPrefix(got, "0 1 * * * keep-me\n15 3 * * * ") || strings.Count(got, "\n") != 2 {
			t.Errorf("failed=%v crontab=%q, want the old line and the new one", failed, got)
		}
	})
}
