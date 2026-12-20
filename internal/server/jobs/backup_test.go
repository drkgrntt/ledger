package jobs

import (
	"context"
	"strings"
	"testing"
	"time"

	"ledger/internal/mail"
)

type recordingSender []mail.Message

func (r *recordingSender) Send(_ context.Context, m mail.Message) error {
	*r = append(*r, m)
	return nil
}

func TestDatabaseBackupJob(t *testing.T) {
	var sent recordingSender
	d := Deps{Mail: &sent, Now: time.Now}
	t.Setenv("OWNER_EMAIL", "owner@example.com")
	for _, name := range []string{"R2_ACCOUNT_ID", "R2_ACCESS_KEY_ID", "R2_SECRET_ACCESS_KEY", "R2_BUCKET"} {
		t.Setenv(name, "")
	}

	t.Setenv("APP_ENV", "local")
	if err := databaseBackup(context.Background(), d); err != nil || len(sent) != 0 {
		t.Fatalf("outside production: %v %d", err, len(sent))
	}

	t.Setenv("APP_ENV", "production")
	if err := databaseBackup(context.Background(), d); err == nil {
		t.Fatal("missing R2 config must fail")
	}
	if len(sent) != 1 || sent[0].To != "owner@example.com" || !strings.Contains(sent[0].Text, "configuration") {
		t.Fatalf("alert: %+v", sent)
	}

	// Without email it still fails, so the failure is logged.
	d.Mail = nil
	if err := databaseBackup(context.Background(), d); err == nil {
		t.Fatal("want an error")
	}
}
