package freshbooks

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// fake issues numbered grants so tests can tell which one was used.
type fake struct {
	grants int
	forms  []string
	bearer []string
}

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/auth/oauth/token":
		_ = r.ParseForm()
		f.forms = append(f.forms, r.PostForm.Encode())
		f.grants++
		n := strconv.Itoa(f.grants)
		_ = json.NewEncoder(w).Encode(grant{Access: "a" + n, Refresh: "r" + n, CreatedAt: time.Now().Unix(), ExpiresIn: 3600})
	case r.URL.Path == "/auth/api/v1/users/me":
		f.bearer = append(f.bearer, r.Header.Get("Authorization"))
		_, _ = io.WriteString(w, `{"response":{"business_memberships":[{"business":{"id":7,"account_id":"abc","name":"Me"}}]}}`)
	case strings.Contains(r.URL.Path, "bill_vendors"):
		http.Error(w, "nope", http.StatusForbidden)
	default:
		_, _ = io.WriteString(w, `{}`)
	}
}

func newClient(t *testing.T) (*Client, *fake) {
	t.Helper()
	f := &fake{}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	c := New("id", "sec", "https://localhost/cb", filepath.Join(t.TempDir(), "sub", "grant.json"))
	c.BaseURL = srv.URL
	return c, f
}

func TestExchangeRefreshAndProbe(t *testing.T) {
	ctx := context.Background()
	c, f := newClient(t)

	if _, err := c.Get(ctx, "/x"); !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("before exchange: %v", err)
	}
	if err := c.Exchange(ctx, "the-code"); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(c.TokenFile); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("credentials file: %v %v", info, err)
	}
	if !strings.Contains(f.forms[0], "grant_type=authorization_code") || !strings.Contains(f.forms[0], "code=the-code") {
		t.Errorf("exchange form: %s", f.forms[0])
	}

	// An expired grant is refreshed once and the new refresh token is kept.
	if err := c.save(grant{Access: "old", Refresh: "r-old", CreatedAt: 1, ExpiresIn: 1}); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "probe")
	var out strings.Builder
	if err := c.Probe(ctx, dir, &out); err != nil {
		t.Fatal(err)
	}
	if f.grants != 2 || !strings.Contains(f.forms[1], "refresh_token=r-old") {
		t.Errorf("refresh: %d %v", f.grants, f.forms)
	}
	if f.bearer[0] != "Bearer a2" {
		t.Errorf("bearer: %v", f.bearer)
	}
	saved, _ := os.ReadFile(c.TokenFile)
	if !strings.Contains(string(saved), `"r2"`) {
		t.Error("rotated refresh token not saved")
	}

	// One forbidden resource does not stop the rest.
	if !strings.Contains(out.String(), "FAIL vendors") || !strings.Contains(out.String(), "1 failed") {
		t.Errorf("output: %s", out.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "time_entries.json")); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "vendors.json")); err == nil {
		t.Error("failed resource should not leave a file")
	}
}

func TestSignInFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"error":"invalid_grant"}`, http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)
	c := New("id", "sec", "https://localhost/cb", filepath.Join(t.TempDir(), "grant.json"))
	c.BaseURL = srv.URL
	if err := c.Exchange(context.Background(), "bad"); err == nil || !strings.Contains(err.Error(), "invalid_grant") {
		t.Fatalf("err: %v", err)
	}
	if _, err := os.Stat(c.TokenFile); err == nil {
		t.Error("nothing should be saved")
	}
}
