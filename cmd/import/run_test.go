package main

import "testing"

func TestGuard(t *testing.T) {
	cases := []struct {
		apply     bool
		env       string
		confirmed bool
		wantErr   bool
	}{
		{false, "production", false, false}, // a dry run is always fine
		{true, "local", false, false},
		{true, "production", false, true},
		{true, "production", true, false},
	}
	for _, c := range cases {
		if err := guard(c.apply, c.env, c.confirmed); (err != nil) != c.wantErr {
			t.Errorf("guard(%v, %q, %v) = %v", c.apply, c.env, c.confirmed, err)
		}
	}
}
