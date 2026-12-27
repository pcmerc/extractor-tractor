// Package mail sends short plain messages through the operator's mail server.
package mail

import (
	"bytes"
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net"
	netmail "net/mail"
	"net/netip"
	"net/smtp"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/pcmerc/extractor-tractor/internal/auth"
)

// Config is what the operator sets up.
type Config struct {
	Server   string // smtp://user@host:587 or smtps://user@host:465
	From     string // an address, with or without a name
	Password string
	Insecure bool // allow an unencrypted connection to another machine
}

// Sender sends messages. It is safe for concurrent use.
type Sender struct {
	host, address, user, password string
	implicit, plain               bool // TLS from the start; none at all
	from                          netmail.Address
	roots                         *tls.Config // for tests
}

// ValidAddress reports whether address is a plain e-mail address, such as
// anna@example.com. Nothing that could add a line or another recipient to a message
// passes.
func ValidAddress(address string) bool {
	if len(address) > 254 || strings.ContainsFunc(address, func(r rune) bool { return r <= ' ' || r > unicode.MaxASCII-1 }) {
		return false
	}
	parsed, err := netmail.ParseAddress(address)
	return err == nil && parsed.Name == "" && parsed.Address == address
}

// New checks the settings. It doesn't connect yet.
func New(config Config) (*Sender, error) {
	server, err := url.Parse(config.Server)
	if err != nil || server.Hostname() == "" || strings.Trim(server.Path, "/") != "" || server.RawQuery != "" {
		return nil, errors.New("the mail server must look like smtp://user@mail.example.com:587 or smtps://user@mail.example.com:465")
	}
	if _, has := server.User.Password(); has {
		return nil, errors.New("put the password of the mail server in a file, not in its address")
	}
	s := &Sender{host: server.Hostname(), user: server.User.Username(), password: config.Password}
	port := ""
	switch server.Scheme {
	case "smtp":
		port = "587"
	case "smtps":
		port, s.implicit = "465", true
	default:
		return nil, fmt.Errorf("the mail server's address starts with %q instead of smtp or smtps", server.Scheme)
	}
	s.address = net.JoinHostPort(s.host, cmp.Or(server.Port(), port))
	if ip, err := netip.ParseAddr(s.host); s.host == "localhost" || err == nil && ip.IsLoopback() {
		s.plain = !s.implicit
	}
	s.plain = s.plain || config.Insecure && !s.implicit
	if (s.user == "") != (s.password == "") {
		return nil, errors.New("the mail server needs both a user name, in its address, and a password, or neither")
	}
	from, err := netmail.ParseAddress(config.From)
	if err != nil || !ValidAddress(from.Address) {
		return nil, errors.New("the sender must be an address, such as stems@example.com or \"Stems <stems@example.com>\"")
	}
	s.from = *from
	return s, nil
}

// Send delivers one message to the mail server. The text has lines of any length.
func (s *Sender) Send(ctx context.Context, to, subject, text string) error {
	if !ValidAddress(to) {
		return errors.New("mail: not an address")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	message, err := s.compose(to, subject, text, time.Now())
	if err != nil {
		return err
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", s.address)
	if err != nil {
		return fmt.Errorf("mail: %w", err)
	}
	defer conn.Close()
	// The smtp package doesn't know contexts.
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	if err := s.deliver(conn, to, message); err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return fmt.Errorf("mail: %w", err)
	}
	return nil
}

func (s *Sender) deliver(conn net.Conn, to string, message []byte) error {
	secure := &tls.Config{ServerName: s.host, MinVersion: tls.VersionTLS12}
	if s.roots != nil {
		secure.RootCAs = s.roots.RootCAs
	}
	if s.implicit {
		conn = tls.Client(conn, secure)
	}
	client, err := smtp.NewClient(conn, s.host)
	if err != nil {
		return err
	}
	defer client.Close()
	if !s.implicit {
		if ok, _ := client.Extension("STARTTLS"); ok {
			if err := client.StartTLS(secure); err != nil {
				return err
			}
		} else if !s.plain {
			// Somebody on the way may have removed the offer.
			return errors.New("the mail server doesn't offer encryption")
		}
	}
	if s.user != "" {
		// Refuses by itself to send the password without encryption to another machine.
		if err := client.Auth(smtp.PlainAuth("", s.user, s.password, s.host)); err != nil {
			return err
		}
	}
	if err := client.Mail(s.from.Address); err != nil {
		return err
	}
	if err := client.Rcpt(to); err != nil {
		return err
	}
	data, err := client.Data()
	if err != nil {
		return err
	}
	if _, err := data.Write(message); err != nil {
		return err
	}
	if err := data.Close(); err != nil {
		return err
	}
	client.Quit() // it is sent, whatever the answer to this
	return nil
}

func (s *Sender) compose(to, subject, text string, now time.Time) ([]byte, error) {
	var message bytes.Buffer
	_, domain, _ := strings.Cut(s.from.Address, "@")
	for _, header := range [][2]string{
		{"From", s.from.String()}, {"To", (&netmail.Address{Address: to}).String()},
		{"Subject", mime.QEncoding.Encode("utf-8", oneLine(subject))},
		{"Date", now.Format(time.RFC1123Z)}, {"Message-ID", "<" + auth.NewSecret() + "@" + domain + ">"},
		{"MIME-Version", "1.0"}, {"Content-Type", "text/plain; charset=utf-8"}, {"Content-Transfer-Encoding", "quoted-printable"},
		{"Auto-Submitted", "auto-generated"}, // so that no holiday notice comes back
	} {
		fmt.Fprintf(&message, "%s: %s\r\n", header[0], header[1])
	}
	message.WriteString("\r\n")
	body := quotedprintable.NewWriter(&message)
	if _, err := body.Write([]byte(strings.ReplaceAll(text, "\n", "\r\n"))); err != nil {
		return nil, err
	}
	err := body.Close() // writes the last line
	return message.Bytes(), err
}

func oneLine(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, text)
}
