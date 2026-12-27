// Package mailtest is a mail server for tests, which keeps what it gets.
package mailtest

import (
	"bufio"
	"crypto/tls"
	"io"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"strings"
	"sync"
	"testing"
	"time"
)

// Message is one that arrived.
type Message struct{ From, To, Subject, Text string }

// Server listens on this machine.
type Server struct {
	Address  string      // host and port
	TLS      *tls.Config // offers STARTTLS if set
	Implicit bool        // encrypted from the start, with TLS
	User     string      // expected in AUTH PLAIN, as "\x00user\x00password" in base64

	mu       sync.Mutex
	messages []Message
}

// New starts a server that ends with the test. Change must be used for settings.
func New(t testing.TB, change func(*Server)) *Server {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Address: listener.Addr().String()}
	if change != nil {
		change(s)
	}
	var wg sync.WaitGroup
	t.Cleanup(func() { listener.Close(); wg.Wait() })
	wg.Go(func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			wg.Go(func() {
				defer conn.Close()
				conn.SetDeadline(time.Now().Add(20 * time.Second))
				if s.Implicit {
					conn = tls.Server(conn, s.TLS)
				}
				s.talk(conn)
			})
		}
	})
	return s
}

// Messages returns what arrived so far.
func (s *Server) Messages() []Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Message(nil), s.messages...)
}

// Wait returns the message with this number, counted from 1, once it is there.
func (s *Server) Wait(t testing.TB, number int) Message {
	t.Helper()
	for range 100 {
		if messages := s.Messages(); len(messages) >= number {
			return messages[number-1]
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("message %d didn't arrive", number)
	return Message{}
}

func (s *Server) talk(conn net.Conn) {
	in := bufio.NewReader(conn)
	say := func(line string) { io.WriteString(conn, line+"\r\n") }
	say("220 test")
	var from, to string
	encrypted, known := s.Implicit, s.User == ""
	for {
		line, err := in.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		verb, rest, _ := strings.Cut(line, " ")
		switch strings.ToUpper(verb) {
		case "EHLO":
			say("250-test")
			if s.TLS != nil && !encrypted {
				say("250-STARTTLS")
			}
			if s.User != "" {
				say("250-AUTH PLAIN")
			}
			say("250 8BITMIME")
		case "STARTTLS":
			say("220 go")
			secured := tls.Server(conn, s.TLS)
			conn, in, encrypted = secured, bufio.NewReader(secured), true
		case "AUTH":
			if known = rest == "PLAIN "+s.User; !known {
				say("535 wrong password")
				continue
			}
			say("235 welcome")
		case "MAIL":
			if from = rest; !known {
				say("530 who are you?")
				continue
			}
			say("250 ok")
		case "RCPT":
			to = strings.TrimSuffix(strings.TrimPrefix(rest, "TO:<"), ">")
			say("250 ok")
		case "DATA":
			say("354 go")
			var data strings.Builder
			for {
				line, err := in.ReadString('\n')
				if err != nil {
					return
				}
				if line == ".\r\n" {
					break
				}
				data.WriteString(strings.TrimPrefix(line, "."))
			}
			if message, err := mail.ReadMessage(strings.NewReader(data.String())); err == nil {
				text, _ := io.ReadAll(quotedprintable.NewReader(message.Body))
				subject, _ := new(mime.WordDecoder).DecodeHeader(message.Header.Get("Subject"))
				s.mu.Lock()
				s.messages = append(s.messages, Message{from, to, subject, strings.ReplaceAll(string(text), "\r\n", "\n")})
				s.mu.Unlock()
			}
			say("250 thanks")
		case "QUIT":
			say("221 bye")
			return
		default:
			say("502 what?")
		}
	}
}
