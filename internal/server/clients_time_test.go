package server_test

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"ledger/internal/clients"
	cal "ledger/internal/dates"
	"ledger/internal/server"
	"ledger/internal/server/deps"
	"ledger/internal/testutil"
	"ledger/internal/timetracking"
)

func TestClientsAndTimePages(t *testing.T) {
	d := deps.New(testutil.NewDB(t), true)
	// 2026-04-01 02:00 UTC is still March in Chicago.
	now := time.Date(2026, 4, 1, 2, 0, 0, 0, time.UTC)
	d.Now = func() time.Time { return now }
	app, err := server.New(d, base)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	res, _ := do(t, app, "POST", "/login", opts{form: addUser(t, d)})
	cookie := cookieFrom(res).Value

	get := func(path string, status int, contains ...string) string {
		t.Helper()
		res, body := do(t, app, "GET", path, opts{cookie: cookie})
		if res.StatusCode != status {
			t.Errorf("GET %s: %d, want %d", path, res.StatusCode, status)
		}
		for _, s := range contains {
			if !strings.Contains(body, s) {
				t.Errorf("GET %s: missing %q", path, s)
			}
		}
		return body
	}
	post := func(path string, form url.Values, status int, contains ...string) string {
		t.Helper()
		if form == nil {
			form = url.Values{}
		}
		res, body := do(t, app, "POST", path, opts{cookie: cookie, form: form})
		if res.StatusCode != status {
			t.Errorf("POST %s: %d, want %d: %s", path, res.StatusCode, status, body)
		}
		for _, s := range contains {
			if !strings.Contains(body, s) {
				t.Errorf("POST %s: missing %q", path, s)
			}
		}
		return res.Header.Get("Location")
	}

	get("/clients/new", 200, "New client")
	post("/clients", url.Values{"name": {"Keep me"}, "rate": {"abc"}}, 422, "rate in dollars", `value="Keep me"`)
	post("/clients", url.Values{"name": {""}}, 422, "Name is required.")
	path := post("/clients", url.Values{"name": {"Acme"}, "rate": {"1,125.50"}}, 303)
	id := uuid.MustParse(strings.TrimPrefix(path, "/clients/"))
	if c, _ := clients.Get(ctx, d.DB, id); c.DefaultRateCents != 112550 {
		t.Errorf("cents: %d", c.DefaultRateCents)
	}
	get(path, 200, "Acme", "1,125.50")
	get(path+"/edit", 200, `value="1,125.50"`)
	post(path, url.Values{"name": {"Acme Co"}, "rate": {"100"}}, 303)
	post(path, url.Values{"name": {"Acme Co"}, "rate": {"-1"}}, 422, "Rate must be")

	post(path+"/projects", url.Values{"name": {""}}, 422, "Project name is required.")
	post(path+"/projects", url.Values{"name": {"Site"}, "rate": {""}}, 303)
	projects, err := clients.ListProjects(ctx, d.DB, id, false)
	if err != nil || len(projects) != 1 || projects[0].RateCents != nil {
		t.Fatalf("project: %+v %v", projects, err)
	}
	project := projects[0].ID.String()
	get("/projects/"+project+"/edit", 200, "Site")
	post("/projects/"+project, url.Values{"name": {"Site"}, "rate": {"x"}}, 422, "rate in dollars")
	post("/projects/"+project, url.Values{"name": {"Site"}, "rate": {"150"}}, 303)

	entry := url.Values{
		"client_id": {id.String()}, "project_id": {project}, "date": {"2026-03-05"},
		"duration": {"1:30"}, "note": {"<b>hi</b>"}, "billable": {"1"},
	}
	with := func(k, v string) url.Values {
		out := url.Values{}
		for key := range entry {
			out.Set(key, entry.Get(key))
		}
		out.Set(k, v)
		return out
	}
	post("/time", with("duration", "25h"), 422, "Enter a duration", `value="25h"`)
	post("/time", with("date", "soon"), 422, "Enter a date.")
	post("/time", with("client_id", ""), 422, "Choose a client.")
	post("/time", with("client_id", "junk"), 404)
	post("/time", with("project_id", uuid.NewString()), 404)
	post("/time", entry, 303)
	body := get("/time", 200, "1:30", "$225.00", `value="2026-03-01"`, `value="2026-03-31"`, "&lt;b&gt;hi")
	if strings.Contains(body, "<b>hi") {
		t.Error("note not escaped")
	}
	get("/time?from=2026-04-01&to=2026-04-30", 200, "No time in this range.")
	get("/time?from=nope", 422, "YYYY-MM-DD")
	get("/time?from=2026-04-02&to=2026-04-01", 422, "after the end date")
	get("/time?client="+uuid.NewString(), 404)
	get("/time?client=junk", 404)

	filter := timetracking.Filter{From: cal.New(2026, 3, 1), To: cal.New(2026, 3, 31)}
	list, _, err := timetracking.List(ctx, d.DB, filter)
	if err != nil || len(list) != 1 {
		t.Fatalf("entries: %v %v", list, err)
	}
	ePath := "/time/" + list[0].ID.String()
	get(ePath+"/edit", 200, `value="1:30"`)
	post(ePath, with("duration", "90m"), 303)
	post(ePath, with("duration", "-1"), 422, "Enter a duration")

	// Timer: start, show on both pages, stop back to the dashboard.
	post("/time/timer/start", url.Values{"client_id": {""}}, 422, "Choose a client.")
	post("/time/timer/start", url.Values{"client_id": {id.String()}}, 303)
	running, err := timetracking.Running(ctx, d.DB)
	if err != nil || running == nil || running.WorkDate.String() != "2026-03-31" {
		t.Fatalf("running: %+v %v", running, err)
	}
	now = now.Add(time.Hour + 2*time.Minute + 3*time.Second)
	get("/", 200, `data-time-elapsed="3723"`, "01:02:03", "/static/js/time.js")
	for _, p := range []string{"/", "/time"} {
		if n := strings.Count(get(p, 200, "01:02:03"), "/static/js/time.js"); n != 1 {
			t.Errorf("%s loads time.js %d times", p, n)
		}
	}
	get("/time/"+running.ID.String()+"/edit", 200)
	post("/time/"+running.ID.String(), entry, 422, "still running")
	if to := post("/time/timer/"+running.ID.String()+"/stop", url.Values{"back": {"/"}}, 303); to != "/" {
		t.Errorf("back: %q", to)
	}
	post("/time/timer/"+running.ID.String()+"/stop", nil, 422, "no longer running")
	post("/time/timer/start", url.Values{"client_id": {id.String()}}, 303)
	running, _ = timetracking.Running(ctx, d.DB)
	if to := post("/time/timer/"+running.ID.String()+"/discard", url.Values{"back": {"https://evil.example"}}, 303); to != "/time" {
		t.Errorf("back: %q", to)
	}
	get("/static/js/time.js", 200)

	// Archiving hides from pickers and lists but not from history.
	post("/projects/"+project+"/archive", nil, 303)
	post(path+"/archive", nil, 303)
	if strings.Contains(get("/clients", 200), "Acme Co") {
		t.Error("archived client listed")
	}
	get("/clients?archived=1", 200, "Acme Co", "Archived")
	if strings.Contains(get("/time", 200, "Acme Co"), `data-client="`+id.String()) {
		t.Error("archived project offered")
	}
	get(ePath+"/edit", 200, "Acme Co", "Site")
	post(path+"/unarchive", nil, 303)
	get("/clients", 200, "Acme Co")

	post(ePath+"/delete", nil, 303)
	get(ePath+"/edit", 404)
	post(ePath+"/delete", nil, 404)

	missing := uuid.NewString()
	for _, p := range []string{"/clients/junk", "/clients/" + missing, "/clients/" + missing + "/edit", "/projects/" + missing + "/edit", "/time/junk/edit"} {
		get(p, 404)
	}
	for _, p := range []string{
		"/clients/" + missing, "/clients/" + missing + "/archive", "/clients/" + missing + "/unarchive",
		"/projects/" + missing, "/projects/" + missing + "/archive", "/time/" + missing,
		"/time/timer/" + missing + "/stop", "/time/timer/junk/discard",
	} {
		post(p, url.Values{"name": {"x"}}, 404)
	}
	post("/clients/"+missing+"/projects", url.Values{"name": {"x"}}, 404)
}
