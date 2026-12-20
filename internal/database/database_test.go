package database

import (
	"context"
	"net/url"
	"testing"
	"time"
)

func TestDSNKeepsSpecialCharacters(t *testing.T) {
	c := Config{Host: "localhost", Port: "5432", Database: "ledger", Username: "a@b", Password: "p@ss:w/rd?#% x"}
	u, err := url.Parse(c.DSN())
	if err != nil {
		t.Fatal(err)
	}
	pw, _ := u.User.Password()
	if u.User.Username() != c.Username || pw != c.Password || u.Host != "localhost:5432" || u.Path != "/ledger" {
		t.Fatalf("round trip lost data: %s", u.Redacted())
	}
}

func TestOpenFailsWhenUnreachable(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	db, err := Open(ctx, Config{Host: "127.0.0.1", Port: "1", Database: "x", Username: "x", Password: "x"}.DSN())
	if err == nil {
		db.Close()
		t.Fatal("expected an error")
	}
}
