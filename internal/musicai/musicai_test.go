package musicai_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pcmerc/extractor-tractor/internal/musicai"
	"github.com/pcmerc/extractor-tractor/internal/musicaitest"
)

type attempt struct {
	job    musicai.Job
	ids    []string
	stages []string
}

func prepare(t *testing.T) *attempt {
	dir := t.TempDir()
	input := filepath.Join(dir, "guitar.flac")
	os.WriteFile(input, []byte("a guitar"), 0o600)
	a := &attempt{}
	a.job = musicai.Job{
		Workflow: musicaitest.Workflow, Input: input, Lead: filepath.Join(dir, "lead"), Rhythm: filepath.Join(dir, "rhythm"), MaxFile: 100,
		Started: func(id string) error { a.ids = append(a.ids, id); return nil },
		Stage:   func(stage string) { a.stages = append(a.stages, stage) },
	}
	return a
}

func TestSplit(t *testing.T) {
	service := musicaitest.New(t)
	a := prepare(t)
	if err := service.Client().Split(t.Context(), musicaitest.Key, a.job); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{a.job.Lead, a.job.Rhythm} {
		if data, err := os.ReadFile(path); err != nil || string(data) != "a guitar" {
			t.Errorf("%s: %q, %v", path, data, err)
		}
	}
	if !slices.Equal(a.ids, []string{"job-1"}) || !slices.Equal(a.stages, []string{musicai.StageSending, musicai.StageSplitting, musicai.StageReceiving}) {
		t.Errorf("ids %v, stages %v", a.ids, a.stages)
	}
	if err := service.Client().Delete(t.Context(), musicaitest.Key, "job-1"); err != nil {
		t.Error(err)
	}
	if _, deleted := service.Seen(); !slices.Equal(deleted, []string{"job-1"}) {
		t.Errorf("deleted %v", deleted)
	}
}

// What was paid for once must not be paid for again.
func TestGoesOn(t *testing.T) {
	service := musicaitest.New(t)
	a := prepare(t)
	a.job.ID = "job-7"
	if err := service.Client().Split(t.Context(), musicaitest.Key, a.job); err != nil {
		t.Fatal(err)
	}
	if started, _ := service.Seen(); started != 0 || len(a.ids) != 0 {
		t.Errorf("started %d jobs, told %v", started, a.ids)
	}
}

func TestWorkflows(t *testing.T) {
	service := musicaitest.New(t)
	list, err := service.Client().Workflows(t.Context(), musicaitest.Key)
	if err != nil || len(list) != 2 || list[0].Slug != musicaitest.Workflow {
		t.Errorf("got %v, %v", list, err)
	}
	for _, key := range []string{"another-key", "", "two\r\nlines: 1", strings.Repeat("x", 500)} {
		if _, err := service.Client().Workflows(t.Context(), key); musicai.Code(err) != musicai.CodeKey {
			t.Errorf("%.20q: %v", key, err)
		}
	}
}

func TestSplitFailures(t *testing.T) {
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Errorf("reached another server: %s", r.URL) }))
	defer elsewhere.Close()
	at := func(method, path string, do func(http.ResponseWriter, *http.Request)) func(http.ResponseWriter, *http.Request) bool {
		return func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method != method || !strings.HasPrefix(r.URL.Path, path) {
				return false
			}
			do(w, r)
			return true
		}
	}
	status := func(code int) func(http.ResponseWriter, *http.Request) {
		return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }
	}
	for name, c := range map[string]struct {
		change func(*musicaitest.Service, *attempt)
		want   string
		forget bool // the job there is of no more use
	}{
		"unknown workflow": {func(_ *musicaitest.Service, a *attempt) { a.job.Workflow = "nothing" }, musicai.CodeWorkflow, false},
		"strange workflow": {func(_ *musicaitest.Service, a *attempt) { a.job.Workflow = "../x?y" }, musicai.CodeWorkflow, false},
		"no credit": {func(s *musicaitest.Service, _ *attempt) {
			s.Break = at("POST", "/v1/job", status(http.StatusPaymentRequired))
		}, musicai.CodeRefused, false},
		"away": {func(s *musicaitest.Service, _ *attempt) {
			s.Break = at("POST", "/v1/job", status(http.StatusBadGateway))
		}, musicai.CodeUnreachable, false},
		"failed job":  {func(s *musicaitest.Service, _ *attempt) { s.Status = "FAILED" }, musicai.CodeFailed, true},
		"job is gone": {func(s *musicaitest.Service, _ *attempt) { s.Break = at("GET", "/v1/job/", status(http.StatusNotFound)) }, musicai.CodeFailed, true},
		"job of another account": {func(s *musicaitest.Service, _ *attempt) {
			s.Break = at("GET", "/v1/job/", status(http.StatusForbidden))
		}, musicai.CodeFailed, true},
		"result has expired": {func(s *musicaitest.Service, _ *attempt) { s.Break = at("GET", "/files/", status(http.StatusNotFound)) }, musicai.CodeFailed, true},
		"result is late": {func(s *musicaitest.Service, _ *attempt) {
			s.Break = at("GET", "/files/", status(http.StatusServiceUnavailable))
		}, musicai.CodeUnreachable, false},
		"names": {func(s *musicaitest.Service, _ *attempt) {
			s.Result = map[string]string{"a": "/files/a", "b": "/files/b"}
		}, musicai.CodeOutputs, true},
		"two leads":         {func(s *musicaitest.Service, _ *attempt) { s.Result["lead 2"] = "/files/c" }, musicai.CodeOutputs, true},
		"too large":         {func(s *musicaitest.Service, _ *attempt) { s.Answer = make([]byte, 101) }, musicai.CodeFailed, true},
		"result elsewhere":  {func(s *musicaitest.Service, _ *attempt) { s.Result["Solo guitar"] = elsewhere.URL + "/x" }, musicai.CodeFailed, true},
		"result in our net": {func(s *musicaitest.Service, _ *attempt) { s.Result["Solo guitar"] = "http://169.254.169.254/latest" }, musicai.CodeFailed, true},
		"redirect of a file": {func(s *musicaitest.Service, _ *attempt) {
			s.Break = at("GET", "/files/", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, elsewhere.URL, http.StatusFound) })
		}, musicai.CodeUnreachable, false},
		"redirect of the API": {func(s *musicaitest.Service, _ *attempt) {
			s.Break = at("GET", "/v1/upload", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, elsewhere.URL, http.StatusFound) })
		}, musicai.CodeRefused, false},
		"upload elsewhere": {func(s *musicaitest.Service, _ *attempt) {
			s.Break = at("GET", "/v1/upload", func(w http.ResponseWriter, _ *http.Request) {
				w.Write([]byte(`{"uploadUrl":"` + elsewhere.URL + `/u","downloadUrl":"` + s.URL + `/files/input"}`))
			})
		}, musicai.CodeUnreachable, false},
	} {
		t.Run(name, func(t *testing.T) {
			service, a := musicaitest.New(t), prepare(t)
			c.change(service, a)
			err := service.Client().Split(t.Context(), musicaitest.Key, a.job)
			if err == nil || musicai.Code(err) != c.want {
				t.Fatalf("got %v, want %s", err, c.want)
			}
			if forgot := len(a.ids) > 0 && a.ids[len(a.ids)-1] == ""; forgot != c.forget {
				t.Errorf("told %q", a.ids)
			}
			if text := err.Error(); strings.Contains(text, musicaitest.Key) || strings.Contains(text, "signature") {
				t.Errorf("the error gives something away: %s", text)
			}
		})
	}
}

// The addresses that the real service gives are fine, and nothing like them.
func TestFileAddresses(t *testing.T) {
	for address, ok := range map[string]bool{
		"https://storage.googleapis.com/bucket/file?X-Goog-Signature=abc": true,
		"https://cdn.music.ai/something/lead.wav":                         true,
		"http://cdn.music.ai/something/lead.wav":                          false,
		"https://cdn.music.ai:8443/lead.wav":                              false,
		"https://user@cdn.music.ai/lead.wav":                              false,
		"https://evilmusic.ai/lead.wav":                                   false,
		"https://cdn.music.ai.evil.com/lead.wav":                          false,
		"https://169.254.169.254/":                                        false,
		"file:///etc/passwd":                                              false,
		"":                                                                false,
	} {
		if err := musicai.CheckFile(address); (err == nil) != ok {
			t.Errorf("%s: %v", address, err)
		}
	}
}

func TestCancel(t *testing.T) {
	service, a := musicaitest.New(t), prepare(t)
	service.Status = "STARTED"
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(200*time.Millisecond, cancel)
	if err := service.Client().Split(ctx, musicaitest.Key, a.job); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
	if !slices.Equal(a.ids, []string{"job-1"}) {
		t.Errorf("told %q", a.ids)
	}
}
