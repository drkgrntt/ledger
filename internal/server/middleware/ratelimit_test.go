package middleware

import (
	"io"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
)

// keyFor runs one request through a Fiber app and returns the rate-limit key
// ClientKey chose for it.
func keyFor(t *testing.T, headers map[string]string) string {
	t.Helper()
	app := fiber.New()
	app.Get("/", func(c *fiber.Ctx) error { return c.SendString(ClientKey(c)) })
	req := httptest.NewRequest("GET", "/", nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	return string(body)
}

func TestClientKey(t *testing.T) {
	cases := []struct {
		name    string
		headers map[string]string
		want    string
	}{
		{"tunnel header is used", map[string]string{"CF-Connecting-IP": "203.0.113.7"}, "203.0.113.7"},
		{"tunnel header beats a spoofed X-Real-IP", map[string]string{"CF-Connecting-IP": "203.0.113.7", "X-Real-IP": "198.51.100.1"}, "203.0.113.7"},
		{"nginx header still works without the tunnel header", map[string]string{"X-Real-IP": "198.51.100.1"}, "198.51.100.1"},
		{"garbage tunnel header falls back to X-Real-IP", map[string]string{"CF-Connecting-IP": "not-an-ip", "X-Real-IP": "198.51.100.1"}, "198.51.100.1"},
		{"IPv6 tunnel visitors are counted per /64 block", map[string]string{"CF-Connecting-IP": "2001:db8:aaaa:bbbb:1:2:3:4"}, "2001:db8:aaaa:bbbb::/64"},
		{"IPv6 X-Real-IP is still counted per /64 block", map[string]string{"X-Real-IP": "2001:db8:cccc:dddd:5:6:7:8"}, "2001:db8:cccc:dddd::/64"},
		{"no headers falls back to the socket address", nil, "0.0.0.0"},
	}
	for _, tc := range cases {
		if got := keyFor(t, tc.headers); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}
