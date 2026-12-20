package freshbooks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Raw file names under the fetch directory, one per resource.
const (
	FileClients         = "clients"
	FileProjects        = "projects"
	FileCategories      = "categories"
	FileInvoices        = "invoices"
	FilePayments        = "payments"
	FileExpenses        = "expenses"
	FileExpenseProfiles = "expense_profiles"
	FileTimeEntries     = "time_entries"
	FileOtherIncome     = "other_income"
)

const (
	perPage     = 100
	maxPages    = 1000
	maxAttempts = 5
	maxWait     = 2 * time.Minute
)

// fetchPlan lists what Fetch reads. Each entry is one or more query strings
// whose results are merged by id: clients need three because the default list
// holds only active ones.
func fetchPlan(b Business) []struct {
	file    string
	path    string
	queries []string
} {
	acct := "/accounting/account/" + b.AccountID + "/"
	biz := "/business/" + strconv.FormatInt(b.BusinessID, 10) + "/"
	type plan = struct {
		file    string
		path    string
		queries []string
	}
	return []plan{
		{FileClients, acct + "users/clients", []string{"", "search[vis_state]=1", "search[vis_state]=2"}},
		{FileProjects, "/projects" + biz + "projects", []string{""}},
		{FileCategories, acct + "expenses/categories", []string{""}},
		{FileInvoices, acct + "invoices/invoices", []string{"include[]=lines"}},
		{FilePayments, acct + "payments/payments", []string{""}},
		{FileExpenses, acct + "expenses/expenses", []string{""}},
		{FileExpenseProfiles, acct + "expenses/expense_profiles", []string{""}},
		{FileTimeEntries, "/timetracking" + biz + "time_entries", []string{""}},
		{FileOtherIncome, acct + "other_incomes/other_incomes", []string{""}},
	}
}

// Fetch reads every record of every resource (read-only GETs, all pages) and
// writes one JSON array per resource into dir. Nothing is written unless every
// resource was read, so the directory is never a mix of two fetches. out gets
// counts only: the records are real financial data.
func (c *Client) Fetch(ctx context.Context, dir string, out io.Writer) error {
	me, err := c.getRetry(ctx, "/auth/api/v1/users/me")
	if err != nil {
		return err
	}
	list, err := Businesses(me)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		return errors.New("no business found for this FreshBooks login")
	}
	if len(list) > 1 {
		fmt.Fprintf(out, "%d businesses found; using the first.\n", len(list))
	}

	files := map[string][]json.RawMessage{}
	for _, p := range fetchPlan(list[0]) {
		var all []json.RawMessage
		seen := map[string]bool{}
		for _, q := range p.queries {
			items, err := c.fetchAll(ctx, p.path, q)
			if err != nil {
				return fmt.Errorf("fetch %s: %w", p.file, err)
			}
			for _, it := range items {
				// Merged queries must not repeat a record.
				var id struct {
					ID json.Number `json:"id"`
				}
				if len(p.queries) > 1 && json.Unmarshal(it, &id) == nil && id.ID != "" {
					if seen[string(id.ID)] {
						continue
					}
					seen[string(id.ID)] = true
				}
				all = append(all, it)
			}
		}
		files[p.file] = all
		fmt.Fprintf(out, "%-18s %d records\n", p.file, len(all))
	}

	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		b, err := json.Marshal(files[n])
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, n+".json"), b, 0o600); err != nil {
			return err
		}
	}
	fmt.Fprintf(out, "Saved %d files to %s. These hold real financial data; keep them out of git.\n", len(names), dir)
	return nil
}

// fetchAll reads every page of one list.
func (c *Client) fetchAll(ctx context.Context, path, query string) ([]json.RawMessage, error) {
	var all []json.RawMessage
	for page := 1; page <= maxPages; page++ {
		q := "page=" + strconv.Itoa(page) + "&per_page=" + strconv.Itoa(perPage)
		if query != "" {
			q += "&" + escapeQuery(query)
		}
		body, err := c.getRetry(ctx, path+"?"+q)
		if err != nil {
			return nil, err
		}
		items, pages, err := readPage(body)
		if err != nil {
			return nil, fmt.Errorf("%s page %d: %w", path, page, err)
		}
		all = append(all, items...)
		if len(items) == 0 || (pages > 0 && page >= pages) || (pages == 0 && len(items) < perPage) {
			return all, nil
		}
	}
	return nil, fmt.Errorf("%s: more than %d pages", path, maxPages)
}

// escapeQuery encodes "key[sub]=value" so the brackets survive.
func escapeQuery(q string) string {
	k, v, _ := strings.Cut(q, "=")
	return url.QueryEscape(k) + "=" + url.QueryEscape(v)
}

// readPage finds the one array in a list response and the page count. Accounting
// paths nest it under response.result (paging beside it); project and time
// paths put it at the top with paging under meta.
func readPage(body []byte) (items []json.RawMessage, pages int, err error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(body, &top); err != nil {
		return nil, 0, errors.New("response is not a JSON object")
	}
	obj := top
	if r, ok := top["response"]; ok {
		var resp map[string]json.RawMessage
		if err := json.Unmarshal(r, &resp); err != nil {
			return nil, 0, errors.New("unexpected response shape")
		}
		res, ok := resp["result"]
		if !ok {
			return nil, 0, errors.New("response has no result")
		}
		if err := json.Unmarshal(res, &obj); err != nil {
			return nil, 0, errors.New("unexpected result shape")
		}
	}
	found := ""
	for k, v := range obj {
		if len(v) > 0 && v[0] == '[' {
			if found != "" {
				return nil, 0, errors.New("response holds more than one list")
			}
			found = k
			if err := json.Unmarshal(v, &items); err != nil {
				return nil, 0, fmt.Errorf("read list: %w", err)
			}
		}
	}
	if found == "" {
		return nil, 0, errors.New("response holds no list")
	}
	pages = intField(obj["pages"])
	if m, ok := obj["meta"]; ok && pages == 0 {
		var meta map[string]json.RawMessage
		if json.Unmarshal(m, &meta) == nil {
			pages = intField(meta["pages"])
		}
	}
	return items, pages, nil
}

func intField(v json.RawMessage) int {
	var n int
	if json.Unmarshal(v, &n) != nil {
		return 0
	}
	return n
}

// getRetry is Get with backoff on 429 and 5xx: at most maxAttempts tries,
// waiting for Retry-After when the server sends it.
func (c *Client) getRetry(ctx context.Context, path string) ([]byte, error) {
	for attempt := 1; ; attempt++ {
		body, err := c.Get(ctx, path)
		var he *HTTPError
		if err == nil || !errors.As(err, &he) || attempt == maxAttempts || (he.Code != 429 && he.Code < 500) {
			return body, err
		}
		wait := he.RetryAfter
		if wait == 0 {
			wait = time.Second << (attempt - 1)
		}
		if err := c.sleep(ctx, min(wait, maxWait)); err != nil {
			return nil, err
		}
	}
}

func (c *Client) sleep(ctx context.Context, d time.Duration) error {
	if c.Sleep != nil {
		return c.Sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
