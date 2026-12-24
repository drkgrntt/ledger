package main

import "testing"

func TestNameRequired(t *testing.T) {
	if run("") == nil {
		t.Fatal("expected an error")
	}
}
