// Package freshbooks reads from the FreshBooks API. It never writes to the
// account. Endpoints come from FreshBooks' Python SDK; see docs/freshbooks.md.
package freshbooks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	apiURL  = "https://api.freshbooks.com"
	authURL = "https://auth.freshbooks.com/oauth/authorize"
	maxBody = 25 << 20
)

// Client is an OAuth client for one FreshBooks account.
type Client struct {
	ID          string
	Secret      string
	RedirectURI string
	TokenFile   string // holds live credentials: keep it under tmp/
	BaseURL     string
	HTTP        *http.Client
	// Sleep replaces the real wait between retries in tests.
	Sleep func(context.Context, time.Duration) error
}

// New returns a client for the real API.
func New(id, secret, redirectURI, tokenFile string) *Client {
	return &Client{
		ID: id, Secret: secret, RedirectURI: redirectURI, TokenFile: tokenFile,
		BaseURL: apiURL, HTTP: &http.Client{Timeout: 30 * time.Second},
	}
}

// AuthorizeURL is where the account owner grants access.
func (c *Client) AuthorizeURL() string {
	return authURL + "?" + url.Values{
		"client_id": {c.ID}, "response_type": {"code"}, "redirect_uri": {c.RedirectURI},
	}.Encode()
}

type grant struct {
	Access    string `json:"access_token"`
	Refresh   string `json:"refresh_token"`
	CreatedAt int64  `json:"created_at"`
	ExpiresIn int64  `json:"expires_in"`
}

func (g grant) expired(now time.Time) bool {
	return now.Unix() >= g.CreatedAt+g.ExpiresIn-60
}

// ErrNotAuthorized means Exchange has not been run yet.
var ErrNotAuthorized = errors.New("freshbooks: not authorized yet")

// Exchange trades the code from the redirect for stored tokens.
func (c *Client) Exchange(ctx context.Context, code string) error {
	_, err := c.requestGrant(ctx, url.Values{"grant_type": {"authorization_code"}, "code": {code}})
	return err
}

func (c *Client) requestGrant(ctx context.Context, form url.Values) (grant, error) {
	form.Set("client_id", c.ID)
	form.Set("client_secret", c.Secret)
	form.Set("redirect_uri", c.RedirectURI)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/auth/oauth/token",
		strings.NewReader(form.Encode()))
	if err != nil {
		return grant{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	body, err := c.do(req)
	if err != nil {
		return grant{}, fmt.Errorf("freshbooks sign in: %w", err)
	}
	var g grant
	if err := json.Unmarshal(body, &g); err != nil || g.Access == "" || g.Refresh == "" {
		return grant{}, errors.New("freshbooks sign in: unexpected response")
	}
	if g.CreatedAt == 0 {
		g.CreatedAt = time.Now().Unix()
	}
	return g, c.save(g)
}

// save replaces the file atomically: a refresh token works only once, so a
// half-written file would mean authorizing all over again.
func (c *Client) save(g grant) error {
	b, err := json.Marshal(g)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(c.TokenFile), 0o700); err != nil {
		return err
	}
	tmp := c.TokenFile + ".new"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, c.TokenFile)
}

func (c *Client) current(ctx context.Context) (grant, error) {
	b, err := os.ReadFile(c.TokenFile)
	if errors.Is(err, fs.ErrNotExist) {
		return grant{}, ErrNotAuthorized
	}
	if err != nil {
		return grant{}, err
	}
	var g grant
	if err := json.Unmarshal(b, &g); err != nil {
		return grant{}, fmt.Errorf("read %s: %w", c.TokenFile, err)
	}
	if !g.expired(time.Now()) {
		return g, nil
	}
	return c.requestGrant(ctx, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {g.Refresh}})
}

// Get fetches an API path such as "/auth/api/v1/users/me" and returns the raw body.
func (c *Client) Get(ctx context.Context, path string) ([]byte, error) {
	g, err := c.current(ctx)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+g.Access)
	return c.do(req)
}

// HTTPError is a non-200 answer. Its text matches what do returned before.
type HTTPError struct {
	Path, Status, Body string
	Code               int
	RetryAfter         time.Duration // from the Retry-After header, 0 if absent
}

func (e *HTTPError) Error() string { return fmt.Sprintf("%s: %s: %s", e.Path, e.Status, e.Body) }

// retryAfter reads the seconds form of the header. The date form is ignored.
func retryAfter(v string) time.Duration {
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n < 0 {
		return 0
	}
	return time.Duration(n) * time.Second
}

func (c *Client) do(req *http.Request) ([]byte, error) {
	req.Header.Set("User-Agent", "ledger-import")
	res, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxBody {
		return nil, fmt.Errorf("%s: response over %d bytes", req.URL.Path, maxBody)
	}
	if res.StatusCode != http.StatusOK {
		// Error bodies name the problem; they are cut short to stay readable.
		return nil, &HTTPError{
			Path: req.URL.Path, Status: res.Status, Code: res.StatusCode, Body: fmt.Sprintf("%.200s", body),
			RetryAfter: retryAfter(res.Header.Get("Retry-After")),
		}
	}
	return body, nil
}
