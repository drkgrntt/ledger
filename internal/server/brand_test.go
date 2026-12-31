package server_test

import (
	"strings"
	"testing"
)

// The header shows the same icon as the tab and the home screen.
func TestHeaderShowsTheAppIcon(t *testing.T) {
	app, d := newApp(t)
	res, _ := do(t, app, "POST", "/login", opts{form: addUser(t, d)})
	_, page := do(t, app, "GET", "/", opts{cookie: cookieFrom(res).Value})
	if want := `<a class="brand" href="/"><img src="/static/icons/icon-192.png?v=`; !strings.Contains(page, want) {
		t.Errorf("header is missing %s", want)
	}
}
