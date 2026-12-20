package mail

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestMailgunSend(t *testing.T) {
	status := http.StatusOK
	got := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Error(err)
			return
		}
		got["path"] = r.URL.Path
		for k, v := range r.MultipartForm.Value {
			got[k] = v[0]
		}
		for _, f := range r.MultipartForm.File["attachment"] {
			open, err := f.Open()
			if err != nil {
				t.Error(err)
				return
			}
			b, _ := io.ReadAll(open)
			got["file"] = f.Filename + ":" + string(b)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"id":"1","message":"Queued"}`))
	}))
	defer srv.Close()

	t.Setenv("MG_DOMAIN", "mg.example.com")
	t.Setenv("MG_KEY", "test-key")
	t.Setenv("MG_FROM", "Me <billing@mg.example.com>")
	t.Setenv("MG_API_BASE", srv.URL+"/v3/")
	s := FromEnv()
	if s == nil {
		t.Fatal("not configured")
	}
	m := Message{To: "a@b.co", ReplyTo: "me@biz.co", Subject: "Invoice 1", Text: "Hello",
		Attachment: &Attachment{Name: "invoice-1.pdf", Data: []byte("%PDF-x")}}
	if err := s.Send(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{
		"path": "/v3/mg.example.com/messages", "from": "Me <billing@mg.example.com>", "to": "a@b.co",
		"h:Reply-To": "me@biz.co", "subject": "Invoice 1", "text": "Hello", "file": "invoice-1.pdf:%PDF-x",
	} {
		if got[k] != want {
			t.Errorf("%s = %q, want %q", k, got[k], want)
		}
	}

	status = http.StatusUnauthorized
	if err := s.Send(context.Background(), m); err == nil {
		t.Error("a rejected message must be an error")
	}
}

func TestFromEnvUnconfigured(t *testing.T) {
	for _, missing := range []string{"MG_DOMAIN", "MG_KEY", "MG_FROM"} {
		t.Setenv("MG_DOMAIN", "d")
		t.Setenv("MG_KEY", "k")
		t.Setenv("MG_FROM", "f@d")
		t.Setenv(missing, "")
		if FromEnv() != nil {
			t.Errorf("configured without %s", missing)
		}
	}
}
