package freshbooks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// api is a fake FreshBooks. It records what was asked and can fail on demand.
type api struct {
	mu       sync.Mutex
	queries  []string
	failures map[string]int // path suffix -> status code to answer, while count lasts
	retry    string
	count    map[string]int
}

func acct(items string, page, pages int, key string) string {
	return fmt.Sprintf(`{"response":{"result":{%q:%s,"page":%d,"pages":%d,"per_page":100,"total":9}}}`, key, items, page, pages)
}

func (a *api) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.count == nil {
		a.count = map[string]int{}
	}
	a.queries = append(a.queries, r.URL.Path+"?"+r.URL.RawQuery)
	q := r.URL.Query()
	page := q.Get("page")
	for suffix, code := range a.failures {
		if strings.HasSuffix(r.URL.Path, suffix) && a.count[suffix] < failCount(code) {
			a.count[suffix]++
			if a.retry != "" {
				w.Header().Set("Retry-After", a.retry)
			}
			http.Error(w, "busy", code%1000)
			return
		}
	}
	if q.Get("per_page") == "" && r.URL.Path != "/auth/api/v1/users/me" {
		http.Error(w, "per_page missing", http.StatusBadRequest)
		return
	}
	switch {
	case r.URL.Path == "/auth/api/v1/users/me":
		fmt.Fprint(w, `{"response":{"business_memberships":[{"business":{"id":7,"account_id":"abc","name":"Test"}}]}}`)
	case strings.HasSuffix(r.URL.Path, "/users/clients"):
		switch q.Get("search[vis_state]") {
		case "1":
			fmt.Fprint(w, acct(`[{"id":4}]`, 1, 1, "clients"))
		case "2":
			fmt.Fprint(w, acct(`[{"id":5},{"id":1}]`, 1, 1, "clients")) // 1 repeats: merged once
		default:
			if page == "1" {
				fmt.Fprint(w, acct(`[{"id":1},{"id":2}]`, 1, 2, "clients"))
			} else {
				fmt.Fprint(w, acct(`[{"id":3}]`, 2, 2, "clients"))
			}
		}
	case strings.HasSuffix(r.URL.Path, "/projects"):
		fmt.Fprintf(w, `{"projects":[{"id":%s}],"meta":{"page":%s,"pages":3,"per_page":100,"total":3}}`, page, page)
	case strings.HasSuffix(r.URL.Path, "/invoices/invoices"):
		if q.Get("include[]") != "lines" {
			http.Error(w, "lines not requested", http.StatusBadRequest)
			return
		}
		fmt.Fprint(w, acct(`[{"id":10,"lines":[]}]`, 1, 1, "invoices"))
	case strings.HasSuffix(r.URL.Path, "/time_entries"):
		fmt.Fprint(w, `{"time_entries":[],"meta":{"page":1,"pages":0,"per_page":100,"total":0}}`)
	default:
		key := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		fmt.Fprint(w, acct(`[{"id":1}]`, 1, 1, key))
	}
}

// failCount: the fake's status is code%1000; code/1000 is how many times to fail.
func failCount(code int) int { return code / 1000 }

func fakeClient(t *testing.T, a *api) (*Client, *[]time.Duration) {
	t.Helper()
	srv := httptest.NewServer(a)
	t.Cleanup(srv.Close)
	file := filepath.Join(t.TempDir(), "grant.json")
	g, _ := json.Marshal(grant{Access: "tok", Refresh: "ref", CreatedAt: time.Now().Unix(), ExpiresIn: 3600})
	if err := os.WriteFile(file, g, 0o600); err != nil {
		t.Fatal(err)
	}
	c := New("id", "sec", "https://localhost/cb", file)
	c.BaseURL = srv.URL
	var slept []time.Duration
	c.Sleep = func(_ context.Context, d time.Duration) error { slept = append(slept, d); return nil }
	return c, &slept
}

func readFile(t *testing.T, dir, name string) []json.RawMessage {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var out []json.RawMessage
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return out
}

func TestFetchPagesAndClientVisStates(t *testing.T) {
	a := &api{}
	c, _ := fakeClient(t, a)
	dir := filepath.Join(t.TempDir(), "raw")
	var out strings.Builder
	if err := c.Fetch(context.Background(), dir, &out); err != nil {
		t.Fatal(err)
	}
	if got := len(readFile(t, dir, FileClients)); got != 5 {
		t.Errorf("clients: %d, want 5 (2 pages + deleted + archived, one repeat merged)", got)
	}
	if got := len(readFile(t, dir, FileProjects)); got != 3 {
		t.Errorf("projects: %d, want 3 pages of one", got)
	}
	if got := len(readFile(t, dir, FileInvoices)); got != 1 {
		t.Errorf("invoices: %d", got)
	}
	if got := len(readFile(t, dir, FileTimeEntries)); got != 0 {
		t.Errorf("time entries: %d", got)
	}
	for _, f := range []string{FileCategories, FilePayments, FileExpenses, FileExpenseProfiles, FileOtherIncome} {
		readFile(t, dir, f)
	}
	joined := strings.Join(a.queries, "\n")
	for _, want := range []string{"search%5Bvis_state%5D=1", "search%5Bvis_state%5D=2", "per_page=100", "/projects/business/7/projects"} {
		if !strings.Contains(joined, want) {
			t.Errorf("no request contained %q:\n%s", want, joined)
		}
	}
	if strings.Contains(out.String(), `"id"`) {
		t.Error("output shows record contents")
	}
	if info, err := os.Stat(filepath.Join(dir, FileClients+".json")); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("raw files must be private: %v %v", err, info)
	}
}

func TestFetchRetriesOn429ThenSucceeds(t *testing.T) {
	a := &api{failures: map[string]int{"/payments/payments": 2000 + 429}, retry: "3"}
	c, slept := fakeClient(t, a)
	if err := c.Fetch(context.Background(), t.TempDir(), &strings.Builder{}); err != nil {
		t.Fatal(err)
	}
	if len(*slept) != 2 || (*slept)[0] != 3*time.Second {
		t.Errorf("waits = %v, want two waits honouring Retry-After: 3", *slept)
	}
}

func TestFetchBacksOffOn5xxWithoutHeader(t *testing.T) {
	a := &api{failures: map[string]int{"/expenses/expenses": 1000 + 503}}
	c, slept := fakeClient(t, a)
	if err := c.Fetch(context.Background(), t.TempDir(), &strings.Builder{}); err != nil {
		t.Fatal(err)
	}
	if len(*slept) != 1 || (*slept)[0] != time.Second {
		t.Errorf("waits = %v, want [1s]", *slept)
	}
}

func TestFetchGivesUpAfterFiveTriesAndWritesNothing(t *testing.T) {
	a := &api{failures: map[string]int{"/expenses/expenses": 99000 + 500}}
	c, slept := fakeClient(t, a)
	dir := filepath.Join(t.TempDir(), "raw")
	err := c.Fetch(context.Background(), dir, &strings.Builder{})
	var he *HTTPError
	if !errors.As(err, &he) || he.Code != 500 || !strings.Contains(err.Error(), "expenses") {
		t.Fatalf("want a 500 error naming the resource, got %v", err)
	}
	if a.count["/expenses/expenses"] != 5 || len(*slept) != 4 {
		t.Errorf("tries = %d, waits = %v; want 5 tries and 4 waits", a.count["/expenses/expenses"], *slept)
	}
	if _, statErr := os.Stat(dir); statErr == nil {
		t.Error("a failed fetch left a directory behind")
	}
}

func TestFetchDoesNotRetryClientErrors(t *testing.T) {
	a := &api{failures: map[string]int{"/payments/payments": 99000 + 403}}
	c, slept := fakeClient(t, a)
	err := c.Fetch(context.Background(), t.TempDir(), &strings.Builder{})
	if err == nil || a.count["/payments/payments"] != 1 || len(*slept) != 0 {
		t.Errorf("403 should fail at once: err=%v tries=%d", err, a.count["/payments/payments"])
	}
}
