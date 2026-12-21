package server_test

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
)

// A phone installs the app from these, and fetches them without signing in.
func TestInstallableApp(t *testing.T) {
	app, _ := newApp(t)
	res, page := do(t, app, "GET", "/login", opts{})
	if res.StatusCode != 200 || !strings.Contains(page, `rel="manifest" href="/static/manifest.json"`) {
		t.Fatalf("login page has no manifest link: %d", res.StatusCode)
	}
	res, body := do(t, app, "GET", "/static/manifest.json", opts{})
	var m struct {
		Display string                        `json:"display"`
		Icons   []struct{ Src, Sizes string } `json:"icons"`
	}
	if res.StatusCode != 200 || json.Unmarshal([]byte(body), &m) != nil || m.Display != "standalone" {
		t.Fatalf("manifest: %d %s", res.StatusCode, body)
	}
	icons := regexp.MustCompile(`/static/icons/[\w-]+\.png`).FindAllString(page, -1)
	for _, i := range m.Icons {
		icons = append(icons, i.Src)
	}
	if len(m.Icons) == 0 || len(icons) == len(m.Icons) {
		t.Fatalf("missing icons: %v", icons)
	}
	for _, src := range icons {
		if res, _ := do(t, app, "GET", src, opts{}); res.StatusCode != 200 || res.Header.Get("Content-Type") != "image/png" {
			t.Errorf("%s: %d %s", src, res.StatusCode, res.Header.Get("Content-Type"))
		}
	}
}
