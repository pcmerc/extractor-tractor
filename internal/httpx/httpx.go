// Package httpx has the small HTTP helpers shared by the engine and web servers.
package httpx

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// idle is how long a transfer may make no progress before it is cut off. It is
// renewed for every chunk, so slow connections work and stalled ones do not.
const idle = 45 * time.Second

// ErrTooLarge reports a request body over the limit.
var ErrTooLarge = errors.New("request body too large")

type body struct {
	io.Reader
	control *http.ResponseController
}

func (b body) Read(p []byte) (int, error) {
	now := time.Now()
	b.control.SetReadDeadline(now.Add(idle))
	// The time allowed for the response started with the request, so without
	// this there would be none left after a long upload.
	b.control.SetWriteDeadline(now.Add(2 * idle))
	n, err := b.Reader.Read(p)
	if err == io.EOF {
		b.control.SetReadDeadline(time.Time{})
	}
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		err = ErrTooLarge
	}
	return n, err
}

// Body returns the request body for a large upload, cut off at limit bytes.
func Body(w http.ResponseWriter, r *http.Request, limit int64) io.Reader {
	return body{http.MaxBytesReader(w, r.Body, limit), http.NewResponseController(w)}
}

type writer struct {
	http.ResponseWriter
	control *http.ResponseController
}

func (w writer) Write(p []byte) (int, error) {
	total := 0
	for len(p) > 0 {
		chunk := p[:min(len(p), 64<<10)]
		w.control.SetWriteDeadline(time.Now().Add(idle))
		n, err := w.ResponseWriter.Write(chunk)
		total += n
		if err != nil {
			return total, err
		}
		p = p[n:]
	}
	return total, nil
}

func (w writer) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// Writer returns a ResponseWriter for a large or slow response.
func Writer(w http.ResponseWriter) http.ResponseWriter {
	control := http.NewResponseController(w)
	// The request has been read. If its deadline passed while we are still
	// answering, the server would take that for a client that hung up.
	control.SetReadDeadline(time.Time{})
	return writer{w, control}
}

// JSON writes a JSON response.
func JSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		slog.Debug("write response", "error", err)
	}
}

// Error writes {"error": code, "message": message}.
func Error(w http.ResponseWriter, status int, code, message string) {
	JSON(w, status, map[string]string{"error": code, "message": message})
}

// ReadJSON decodes a small JSON request body, refusing anything unexpected.
func ReadJSON(w http.ResponseWriter, r *http.Request, into any) error {
	return ReadLongJSON(w, r, into, 64<<10)
}

// ReadLongJSON does the same with another limit, in bytes.
func ReadLongJSON(w http.ResponseWriter, r *http.Request, into any, limit int64) error {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(into); err != nil {
		return err
	}
	if decoder.More() {
		return errors.New("unexpected data after the JSON body")
	}
	return nil
}

// NewServer returns a server with conservative limits. Handlers for large
// transfers extend their own deadlines through Body and Writer.
func NewServer(handler http.Handler) *http.Server {
	return &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    16 << 10,
		ErrorLog:          slog.NewLogLogger(slog.Default().Handler(), slog.LevelDebug),
	}
}

// CheckURL accepts HTTPS addresses, and plain HTTP only for this machine or
// when insecure is set, because tokens and recordings would be readable by
// anyone on the way.
func CheckURL(raw string, insecure bool) (*url.URL, error) {
	base, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}
	if base.Host == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" {
		return nil, fmt.Errorf("%q is not a plain http(s) address", raw)
	}
	switch base.Scheme {
	case "https":
	case "http":
		ip := net.ParseIP(base.Hostname())
		if local := base.Hostname() == "localhost" || (ip != nil && ip.IsLoopback()); !local && !insecure {
			return nil, fmt.Errorf("%s would send data unencrypted; use https, or allow it explicitly if the network is private", raw)
		}
	default:
		return nil, fmt.Errorf("%q is not a plain http(s) address", raw)
	}
	base.Path = strings.TrimRight(base.Path, "/")
	return base, nil
}
