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
	if run("") == nil {
		t.Fatal("expected an error")
	}
}
