// Package musicaitest provides a stand-in for Music.AI, so that tests cost nothing
// and send nothing anywhere.
package musicaitest

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/pcmerc/extractor-tractor/internal/musicai"
)

// Key is the only one that the service accepts.
const Key = "secret-key-of-alice"

// Workflow is the only one that it can start.
const Workflow = "lead-and-rhythm"

// Service is the stand-in. Tests may change the first fields before they use it.
type Service struct {
	Result map[string]string // names of results; the values are paths on this server, or whole addresses
	Status string            // of every job
	Answer []byte            // what every result contains; empty for what was uploaded
	Break  func(w http.ResponseWriter, r *http.Request) bool

	*httptest.Server
	mu       sync.Mutex
	started  int
	deleted  []string
	uploaded []byte
	problems []string
}

// New starts the service.
func New(t *testing.T) *Service {
	t.Helper()
	s := &Service{Status: "SUCCEEDED", Result: map[string]string{"Solo guitar": "/files/lead", "Rhythm guitar": "/files/rhythm", "Other": "/files/other"}}
	mux := http.NewServeMux()
	reply := func(w http.ResponseWriter, value any) { json.NewEncoder(w).Encode(value) }
	mux.HandleFunc("GET /v1/workflow", func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]any{"workflows": []map[string]string{
			{"id": "1", "name": "Mastering", "slug": "mastering"}, {"id": "2", "name": "Evil", "slug": "../../job"},
			{"id": "3", "name": "Lead and rhythm guitar", "slug": Workflow},
		}})
	})
	mux.HandleFunc("GET /v1/upload", func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]string{"uploadUrl": s.URL + "/files/input?signature=abc", "downloadUrl": s.URL + "/files/input"})
	})
	mux.HandleFunc("POST /v1/job", func(w http.ResponseWriter, r *http.Request) {
		var job struct {
			Name, Workflow string
			Params         map[string]string
		}
		json.NewDecoder(r.Body).Decode(&job)
		if job.Workflow != Workflow {
			http.Error(w, "{}", http.StatusNotFound)
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if job.Params["inputUrl"] != s.URL+"/files/input" || len(s.uploaded) == 0 {
			s.problems = append(s.problems, "a job without its file")
		}
		s.started++
		reply(w, map[string]string{"id": fmt.Sprintf("job-%d", s.started)})
	})
	mux.HandleFunc("GET /v1/job/{id}", func(w http.ResponseWriter, r *http.Request) {
		result := map[string]string{}
		for name, address := range s.Result {
			if strings.HasPrefix(address, "/") {
				address = s.URL + address
			}
			result[name] = address
		}
		reply(w, map[string]any{"id": r.PathValue("id"), "status": s.Status, "result": result, "error": map[string]string{"code": "BAD_INPUT"}})
	})
	mux.HandleFunc("DELETE /v1/job/{id}", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.deleted = append(s.deleted, r.PathValue("id"))
		reply(w, map[string]string{"id": r.PathValue("id")})
	})
	mux.HandleFunc("PUT /files/input", func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.uploaded = data
		s.mu.Unlock()
	})
	mux.HandleFunc("GET /files/{name}", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if len(s.Answer) > 0 {
			w.Write(s.Answer)
			return
		}
		w.Write(s.uploaded)
	})
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		isFile := strings.HasPrefix(r.URL.Path, "/files/")
		if key := r.Header.Get("Authorization"); isFile && key != "" {
			s.mu.Lock()
			s.problems = append(s.problems, "the key went to where files are")
			s.mu.Unlock()
		} else if !isFile && key != Key {
			http.Error(w, "{}", http.StatusUnauthorized)
			return
		}
		if s.Break == nil || !s.Break(w, r) {
			mux.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(func() {
		s.Close()
		for _, problem := range s.problems {
			t.Error("Music.AI:", problem)
		}
	})
	return s
}

// Client returns one that uses the service.
func (s *Service) Client() *musicai.Client {
	return musicai.New(s.URL+"/v1", strings.TrimPrefix(s.URL, "http://"))
}

// Seen returns how many jobs were started, and which are gone.
func (s *Service) Seen() (started int, deleted []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.started, slices.Clone(s.deleted)
}

// Uploaded returns the last file.
func (s *Service) Uploaded() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.uploaded)
}
