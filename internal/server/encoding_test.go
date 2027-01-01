package server_test

import (
	"bytes"
	"compress/gzip"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/drkgrntt/appkit/mcpauth"
	"github.com/google/uuid"
)

// A compressed body is decompressed with no size limit, so BodyLimit would not
// bound it. Every route refuses one before reading it.
func TestCompressedRequestsAreRefused(t *testing.T) {
	app, d := newApp(t)

	// A good login, gzipped: if it signs in, the app decompressed it.
	var plain bytes.Buffer
	w := multipart.NewWriter(&plain)
	for name, values := range addUser(t, d) {
		if err := w.WriteField(name, values[0]); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	var packed bytes.Buffer
	z := gzip.NewWriter(&packed)
	z.Write(plain.Bytes())
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}

	for _, route := range []string{"POST /login", "POST /oauth/token", "POST /oauth/register", "POST /mcp", "POST " + mcpauth.OrgPath(uuid.New())} {
		method, path, _ := strings.Cut(route, " ")
		path = strings.TrimSpace(path)
		req := httptest.NewRequest(method, path, bytes.NewReader(packed.Bytes()))
		req.Header.Set("Content-Type", w.FormDataContentType())
		req.Header.Set("Content-Encoding", "gzip")
		req.Header.Set("Origin", base)
		res, err := app.Test(req, -1)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != http.StatusUnsupportedMediaType || res.Header.Get("Set-Cookie") != "" {
			t.Errorf("%s: %d, cookie %v", route, res.StatusCode, res.Header.Get("Set-Cookie") != "")
		}
	}
}
