package mail

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	netmail "net/mail"
	"strings"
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

// The org's name is shown as the sender, on the configured address, and cannot
// add headers, addresses or recipients.
func TestFromName(t *testing.T) {
	var from, to string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			// A message with no attachment is not multipart.
			if err := r.ParseForm(); err != nil {
				t.Error(err)
			}
		}
		from, to = r.FormValue("from"), r.FormValue("to")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"1","message":"Queued"}`))
	}))
	defer srv.Close()
	t.Setenv("MG_DOMAIN", "mg.example.com")
	t.Setenv("MG_KEY", "test-key")
	t.Setenv("MG_API_BASE", srv.URL+"/v3")

	for _, configured := range []string{"Server <billing@mg.example.com>", "billing@mg.example.com"} {
		t.Setenv("MG_FROM", configured)
		s := FromEnv()
		send := func(name string) {
			t.Helper()
			if err := s.Send(context.Background(), Message{To: "a@b.co", FromName: name, Subject: "s", Text: "t"}); err != nil {
				t.Fatal(err)
			}
		}
		for name, want := range map[string]string{
			"Riverbend Web Studio":                 "Riverbend Web Studio",
			`Smith, Jones & "Co" <x@evil.example>`: `Smith, Jones & "Co" <x@evil.example>`,
			"Caf\u00e9 M\u00fcller":                "Caf\u00e9 M\u00fcller",
			"Acme\r\nBcc: x@evil.example":          "Acme  Bcc: x@evil.example",
		} {
			send(name)
			if strings.ContainsAny(from, "\r\n") {
				t.Errorf("%q: line break in From %q", name, from)
			}
			list, err := netmail.ParseAddressList(from)
			if err != nil || len(list) != 1 || list[0].Address != "billing@mg.example.com" || list[0].Name != want {
				t.Errorf("%q: From %q parsed as %v %v", name, from, list, err)
			}
			if to != "a@b.co" {
				t.Errorf("%q: to %q", name, to)
			}
		}
		for _, blank := range []string{"", "  ", "\r\n"} {
			send(blank)
			if from != configured {
				t.Errorf("blank name %q: From %q, want %q", blank, from, configured)
			}
		}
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
