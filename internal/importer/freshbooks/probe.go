package freshbooks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
)

// Business is the pair of ids the API paths need.
type Business struct {
	AccountID  string
	BusinessID int64
	Name       string
}

// Businesses reads the memberships from the identity response. This shape is
// not in the SDK, so Probe saves the response for checking.
func Businesses(me []byte) ([]Business, error) {
	var v struct {
		Response struct {
			Memberships []struct {
				Business struct {
					ID        int64  `json:"id"`
					AccountID string `json:"account_id"`
					Name      string `json:"name"`
				} `json:"business"`
			} `json:"business_memberships"`
		} `json:"response"`
	}
	if err := json.Unmarshal(me, &v); err != nil {
		return nil, fmt.Errorf("read identity: %w", err)
	}
	var out []Business
	for _, m := range v.Response.Memberships {
		if m.Business.AccountID != "" && m.Business.ID != 0 {
			out = append(out, Business{m.Business.AccountID, m.Business.ID, m.Business.Name})
		}
	}
	return out, nil
}

type resource struct{ name, path string }

func resources(b Business) []resource {
	acct := "/accounting/account/" + b.AccountID + "/"
	biz := "/business/" + strconv.FormatInt(b.BusinessID, 10) + "/"
	page := "?page=1&per_page=15"
	return []resource{
		{"clients", acct + "users/clients" + page},
		{"projects", "/projects" + biz + "projects" + page},
		{"categories", acct + "expenses/categories" + page},
		{"vendors", acct + "bill_vendors/bill_vendors" + page},
		{"invoices", acct + "invoices/invoices" + page + "&include%5B%5D=lines"},
		{"payments", acct + "payments/payments" + page},
		{"expenses", acct + "expenses/expenses" + page},
		// Include names for receipts are not in the SDK; this one is a guess to verify.
		{"expenses_with_attachment", acct + "expenses/expenses" + page + "&include%5B%5D=attachment"},
		{"invoice_profiles", acct + "invoice_profiles/invoice_profiles" + page + "&include%5B%5D=lines"},
		// Also a guess: the SDK has no recurring expense resource.
		{"expense_profiles", acct + "expenses/expense_profiles" + page},
		{"time_entries", "/timetracking" + biz + "time_entries" + page},
		{"services", "/comments" + biz + "services" + page},
		{"taxes", acct + "taxes/taxes" + page},
		{"other_income", acct + "other_incomes/other_incomes" + page},
	}
}

// Probe saves the identity and one page of each resource into dir, so the
// importer is built from what the API really returns. A resource that fails is
// reported and skipped.
func (c *Client) Probe(ctx context.Context, dir string, out io.Writer) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	write := func(name string, body []byte) error {
		return os.WriteFile(filepath.Join(dir, name+".json"), body, 0o600)
	}
	me, err := c.Get(ctx, "/auth/api/v1/users/me")
	if err != nil {
		return err
	}
	if err := write("me", me); err != nil {
		return err
	}
	list, err := Businesses(me)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		return fmt.Errorf("no business found: check %s", filepath.Join(dir, "me.json"))
	}
	if len(list) > 1 {
		fmt.Fprintf(out, "%d businesses found; probing the first (%s).\n", len(list), list[0].Name)
	}
	failed := 0
	for _, r := range resources(list[0]) {
		body, err := c.Get(ctx, r.path)
		if errors.Is(err, context.Canceled) {
			return err
		}
		if err != nil {
			failed++
			fmt.Fprintf(out, "FAIL %-26s %v\n", r.name, err)
			continue
		}
		if err := write(r.name, body); err != nil {
			return err
		}
		fmt.Fprintf(out, "ok   %-26s %d bytes\n", r.name, len(body))
	}
	fmt.Fprintf(out, "Saved to %s. %d failed.\n", dir, failed)
	return nil
}
