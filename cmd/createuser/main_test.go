package main

import (
	"strings"
	"testing"
)

func TestFirstLine(t *testing.T) {
	for in, want := range map[string]string{"pw 1 \n": "pw 1 ", "pw\r\nmore": "pw", "pw": "pw", "": ""} {
		if got, err := firstLine(strings.NewReader(in)); err != nil || got != want {
			t.Errorf("firstLine(%q) = %q, %v", in, got, err)
		}
	}
}

func TestEmailRequired(t *testing.T) {
	if run(options{}) == nil {
		t.Fatal("expected an error")
	}
}

func TestOrgRequiredToCreateOrJoin(t *testing.T) {
	for _, o := range []options{
		{email: "a@b.co"},
		{email: "a@b.co", org: "not-an-id"},
		{email: "a@b.co", join: true},
		{email: "a@b.co", reset: true, join: true},
	} {
		if run(o) == nil {
			t.Errorf("%+v: expected an error", o)
		}
	}
}
