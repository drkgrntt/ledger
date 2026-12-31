package server_test

import (
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"ledger/internal/clients"
	"ledger/internal/expenses"
	"ledger/internal/server"
	"ledger/internal/server/deps"
	"ledger/internal/testutil"
)

// Form conveniences: defaults on new records, where a save lands, empty states
// and confirmations.
func TestFormDefaults(t *testing.T) {
	d := deps.New(testutil.NewDB(t), true)
	// 2026-04-01 02:00 UTC is still March in Chicago.
	d.Now = func() time.Time { return time.Date(2026, 4, 1, 2, 0, 0, 0, time.UTC) }
	app, err := server.New(d, base)
	if err != nil {
		t.Fatal(err)
	}
	res, _ := do(t, app, "POST", "/login", opts{form: addUser(t, d)})
	ctx := testOrg(t, d)
	cookie := cookieFrom(res).Value

	get := func(path string) string {
		t.Helper()
		res, body := do(t, app, "GET", path, opts{cookie: cookie})
		if res.StatusCode != 200 {
			t.Fatalf("GET %s: %d", path, res.StatusCode)
		}
		return body
	}
	post := func(path string, form url.Values) string {
		t.Helper()
		res, body := do(t, app, "POST", path, opts{cookie: cookie, form: form})
		if res.StatusCode != 303 {
			t.Fatalf("POST %s: %d: %s", path, res.StatusCode, body)
		}
		return res.Header.Get("Location")
	}
	has := func(path, want string) {
		t.Helper()
		if !strings.Contains(get(path), want) {
			t.Errorf("GET %s: missing %q", path, want)
		}
	}
	lacks := func(path, unwanted string) {
		t.Helper()
		if strings.Contains(get(path), unwanted) {
			t.Errorf("GET %s: has %q", path, unwanted)
		}
	}
	// selected counts the pre-chosen options with this value.
	selected := func(path, value string) int {
		t.Helper()
		re := regexp.MustCompile(`<option value="` + regexp.QuoteMeta(value) + `"[^>]*\sselected[\s>]`)
		return len(re.FindAllString(get(path), -1))
	}
	focused := func(path, field string) {
		t.Helper()
		re := regexp.MustCompile(`<(input|select)[^>]*name="` + field + `"[^>]*\sautofocus[\s/>]`)
		if !re.MatchString(get(path)) {
			t.Errorf("GET %s: %s is not focused", path, field)
		}
	}

	// With no clients, the forms that need one say where to add it.
	for _, path := range []string{"/invoices/new", "/invoices/from-time", "/time"} {
		has(path, "Add a client first.")
	}

	add := func(name string) string {
		t.Helper()
		id, err := clients.Create(ctx, d.DB, clients.Input{Name: name})
		if err != nil {
			t.Fatal(err)
		}
		return id.ID.String()
	}
	acme := add("Acme")

	// The only client is chosen on new records.
	for path, want := range map[string]int{"/invoices/new": 1, "/invoices/from-time": 1, "/time": 2} {
		if n := selected(path, acme); n != want {
			t.Errorf("GET %s: %d forms have the only client chosen, want %d", path, n, want)
		}
		lacks(path, "Add a client first.")
	}

	other := add("Beta")
	for _, path := range []string{"/invoices/new", "/invoices/from-time", "/time"} {
		if n := selected(path, acme) + selected(path, other); n != 0 {
			t.Errorf("GET %s: guessed between two clients", path)
		}
	}
	// Coming from one client's pages carries it into new records. On /time the
	// third selected option is the filter itself.
	if n := selected("/time?client="+other, other); n != 3 {
		t.Errorf("time filtered by client: %d selected, want 3", n)
	}
	has("/invoices?client_id="+other, `href="/invoices/new?client_id=`+other+`"`)
	has("/invoices?client_id="+other, `href="/invoices/from-time?client_id=`+other+`"`)
	has("/invoices", `href="/invoices/new"`)

	// The only category is chosen on new records.
	cat, err := expenses.CreateCategory(ctx, d.DB, expenses.CategoryInput{Name: "Software"})
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/expenses/new", "/recurring/new"} {
		if selected(path, cat.String()) != 1 {
			t.Errorf("GET %s: the only category is not chosen", path)
		}
	}
	if _, err := expenses.CreateCategory(ctx, d.DB, expenses.CategoryInput{Name: "Travel"}); err != nil {
		t.Fatal(err)
	}
	if selected("/expenses/new", cat.String()) != 0 {
		t.Error("guessed between two categories")
	}

	// Create forms start in their main field; edit forms do not.
	focused("/clients/new", "name")
	focused("/expenses/new", "vendor")
	focused("/recurring/new", "vendor")
	focused("/mileage/new", "miles")
	focused("/invoices/new", "client_id")
	focused("/invoices/from-time", "client_id")
	lacks("/clients/"+acme+"/edit", "autofocus")
	lacks("/invoices", "autofocus")
	// The browser must not fill a client's details with the user's own.
	has("/clients/new", `name="email" type="email" value="" autocomplete="off" maxlength="200"`)

	// A saved time entry is visible where the save lands.
	entry := func(date string) url.Values {
		return url.Values{"client_id": {acme}, "date": {date}, "duration": {"1"}, "note": {"n " + date}}
	}
	if got := post("/time", entry("2026-03-02")); got != "/time" {
		t.Errorf("this month: %q", got)
	}
	got := post("/time", entry("2026-02-10"))
	if got != "/time?from=2026-02-01&to=2026-02-28" {
		t.Errorf("earlier month: %q", got)
	}
	m := regexp.MustCompile(`href="(/time/[^"]+/edit)"`).FindStringSubmatch(get(got))
	if m == nil {
		t.Fatal("no entry to edit")
	}
	lacks(m[1], "autofocus")
	if got := post(strings.TrimSuffix(m[1], "/edit"), entry("2025-12-31")); got != "/time?from=2025-12-01&to=2025-12-31" {
		t.Errorf("edited into another month: %q", got)
	}

	// So is a saved expense, whose list shows one year.
	charge := func(date string) url.Values {
		return url.Values{"date": {date}, "vendor": {"V"}, "category": {cat.String()}, "amount": {"5"}}
	}
	path := post("/expenses", charge("2026-03-02"))
	lacks(path, "autofocus")
	if got := post(path, charge("2026-01-05")); got != "/expenses" {
		t.Errorf("this year: %q", got)
	}
	if got := post(path, charge("2024-06-05")); got != "/expenses?from=2024-01-01&to=2024-12-31" {
		t.Errorf("earlier year: %q", got)
	}

	// Archiving a project cannot be undone, so it asks first.
	post("/clients/"+acme+"/projects", url.Values{"name": {"Site"}})
	m = regexp.MustCompile(`href="(/projects/[^"]+/edit)"`).FindStringSubmatch(get("/clients/" + acme))
	if m == nil {
		t.Fatal("no project")
	}
	has(m[1], `data-time-confirm="Archive this project? It cannot be unarchived."`)
	has(m[1], "js/time.js")
}
