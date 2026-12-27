package mail

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pcmerc/extractor-tractor/internal/mailtest"
)

func TestSettings(t *testing.T) {
	for _, bad := range []Config{
		{Server: "", From: "a@example.com"}, {Server: "mail.example.com:587", From: "a@example.com"}, {Server: "https://mail.example.com", From: "a@example.com"},
		{Server: "smtp://user:secret@mail.example.com", From: "a@example.com"}, {Server: "smtp://user@mail.example.com", From: "a@example.com"},
		{Server: "smtp://mail.example.com", From: "a@example.com", Password: "x"}, {Server: "smtp://mail.example.com", From: "nobody"},
		{Server: "smtp://mail.example.com/x", From: "a@example.com"},
	} {
		if _, err := New(bad); err == nil {
			t.Errorf("%+v was accepted", bad)
		}
	}
	for server, want := range map[string]Sender{
		"smtp://me%40example.com@mail.example.com": {address: "mail.example.com:587", user: "me@example.com"},
		"smtps://me@mail.example.com":              {address: "mail.example.com:465", user: "me", implicit: true},
		"smtp://me@[::1]:25":                       {address: "[::1]:25", user: "me", plain: true},
	} {
		got, err := New(Config{Server: server, From: "Stems <stems@example.com>", Password: "x"})
		if err != nil || got.address != want.address || got.user != want.user || got.implicit != want.implicit || got.plain != want.plain {
			t.Errorf("%s: got %+v, %v", server, got, err)
		}
	}
}

func TestValidAddress(t *testing.T) {
	for address, want := range map[string]bool{
		"anna@example.com": true, "anna+stems@mail.example.co.uk": true, "o'neil@example.com": true,
		"": false, "anna": false, "anna@": false, "Anna <anna@example.com>": false, "anna@example.com, bob@example.com": false,
		"anna@example.com\r\nBcc: x@example.com": false, "anna@example.com\n": false, "\"a b\"@example.com": false, "ånna@example.com": false,
		strings.Repeat("a", 250) + "@example.com": false,
	} {
		if got := ValidAddress(address); got != want {
			t.Errorf("%q: got %v", address, got)
		}
	}
}

func TestSend(t *testing.T) {
	// The certificate of a test server is for example.com and 127.0.0.1.
	https := httptest.NewTLSServer(nil)
	defer https.Close()
	roots := x509.NewCertPool()
	roots.AddCert(https.Certificate())
	secure := &tls.Config{Certificates: https.TLS.Certificates}
	login := base64.StdEncoding.EncodeToString([]byte("\x00me\x00secret"))

	text := "Hällo,\n.\n.hidden\n" + strings.Repeat("long ", 60) + "\nhttps://example.com/#/reset/a=b\n"
	for name, server := range map[string]*mailtest.Server{
		"smtp":  mailtest.New(t, func(s *mailtest.Server) { s.TLS, s.User = secure, login }),
		"smtps": mailtest.New(t, func(s *mailtest.Server) { s.TLS, s.User, s.Implicit = secure, login, true }),
	} {
		sender, err := New(Config{Server: name + "://me@" + server.Address, From: "Sägewerk <stems@example.com>", Password: "secret"})
		if err != nil {
			t.Fatal(err)
		}
		if err := sender.Send(t.Context(), "anna@example.com", "x", "x"); err == nil {
			t.Errorf("%s: trusted an unknown certificate", name)
		}
		sender.roots = &tls.Config{RootCAs: roots}
		if err := sender.Send(t.Context(), "anna@example.com", "Neues Paßwort\r\nBcc: bob@example.com", text); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := server.Wait(t, 1); got != (mailtest.Message{From: "FROM:<stems@example.com> BODY=8BITMIME", To: "anna@example.com", Subject: "Neues Paßwort  Bcc: bob@example.com", Text: text}) {
			t.Errorf("%s: got %+v", name, got)
		}
		sender.password = "wrong"
		if err := sender.Send(t.Context(), "anna@example.com", "x", "x"); err == nil || len(server.Messages()) != 1 {
			t.Errorf("%s: sent with a wrong password: %v", name, err)
		}
		if err := sender.Send(t.Context(), "anna@example.com\r\nDATA", "x", "x"); err == nil {
			t.Errorf("%s: sent to two lines", name)
		}
	}

	// Without encryption only to this machine, or when the operator insists.
	open := mailtest.New(t, nil)
	sender, _ := New(Config{Server: "smtp://" + open.Address, From: "stems@example.com"})
	if err := sender.Send(t.Context(), "anna@example.com", "x", "x"); err != nil {
		t.Error(err)
	}
	sender.plain = false // as for another machine
	if err := sender.Send(t.Context(), "anna@example.com", "x", "x"); err == nil || len(open.Messages()) != 1 {
		t.Errorf("sent without encryption: %v", err)
	}
}

func TestComposeKeepsHeadersOnTheirLines(t *testing.T) {
	sender, _ := New(Config{Server: "smtp://localhost", From: "stems@example.com"})
	message, err := sender.compose("anna@example.com", "a\nb", "c", time.Unix(0, 0))
	if err != nil || strings.Contains(string(message), "\nb") || !strings.HasSuffix(string(message), "\r\n\r\nc") {
		t.Errorf("got %q, %v", message, err)
	}
}
