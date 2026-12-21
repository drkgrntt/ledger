package server_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// A phone installs the app from these, and fetches them without signing in.
func TestInstallableApp(t *testing.T) {
	app, _ := newApp(t)
	res, page := do(t, app, "GET", "/login", opts{})
	if res.StatusCode != 200 || !strings.Contains(page, `rel="manifest" href="/static/manifest.json?v=`) {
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

// A CDN keeps static files for hours, so their links must change with them.
func TestStaticLinksAreVersioned(t *testing.T) {
	app, _ := newApp(t)
	_, page := do(t, app, "GET", "/login", opts{})
	links := regexp.MustCompile(`(?:href|src)="(/static/[^"]+)"`).FindAllStringSubmatch(page, -1)
	if len(links) == 0 {
		t.Fatal("no static links")
	}
	versioned := regexp.MustCompile(`\?v=[0-9a-f]{12}$`)
	for _, l := range links {
		if !versioned.MatchString(l[1]) {
			t.Errorf("unversioned: %s", l[1])
			continue
		}
		if res, _ := do(t, app, "GET", l[1], opts{}); res.StatusCode != 200 {
			t.Errorf("%s: %d", l[1], res.StatusCode)
		}
	}
}

// Pages behind sign-in load their own scripts, so check the templates themselves.
func TestNoTemplateLinksStaticDirectly(t *testing.T) {
	files, err := filepath.Glob("../views/*.templ")
	if err != nil || len(files) == 0 {
		t.Fatalf("no templates: %v", err)
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), `="/static/`) {
			t.Errorf("%s: use asset() for static links", f)
		}
	}
}
