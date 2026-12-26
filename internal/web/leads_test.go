package web

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pcmerc/extractor-tractor/internal/engine"
	"github.com/pcmerc/extractor-tractor/internal/enginetest"
	"github.com/pcmerc/extractor-tractor/internal/musicai"
	"github.com/pcmerc/extractor-tractor/internal/musicaitest"
	"github.com/pcmerc/extractor-tractor/internal/store"
)

func partNames(parts []engine.Stem) string {
	names := []string{}
	for _, part := range parts {
		names = append(names, part.Name)
	}
	return strings.Join(names, " ")
}

// The local split needs nothing but the engine.
func TestGuitarParts(t *testing.T) {
	a := start(t, enginetest.New(t, enginetest.Works), nil)
	alice := a.user("alice")
	_, job := alice.upload(enginetest.Song(t, "wav"), "a.wav")
	job = alice.wait(job.ID)
	if partNames(job.Parts) != "guitar-middle guitar-sides" || job.Lead != nil {
		t.Errorf("parts %v, lead %v", job.Parts, job.Lead)
	}
	base := "/api/jobs/" + job.ID
	for file, want := range map[string]int{"guitar-middle.mp3": 200, "guitar-sides.flac": 200, "guitar-lead.mp3": 404, "guitar-middle.wav": 404} {
		if status, _, _ := alice.send("GET", base+"/stems/"+file, nil, nil); status != want {
			t.Errorf("%s: got %d", file, status)
		}
	}
	_, data, _ := alice.send("GET", base+"/archive", nil, nil)
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	apart := 0
	for _, file := range archive.File {
		if strings.HasPrefix(file.Name, "guitar parts/a - guitar-") {
			apart++
		}
	}
	if len(archive.File) != 8 || apart != 2 {
		t.Errorf("%d files in the archive, %d of them parts", len(archive.File), apart)
	}
	settings := func(split, track string) int {
		status, _ := alice.json("PATCH", base+"/practice", map[string]any{"player": map[string]any{
			"tracks": []map[string]any{{"name": track, "mute": true, "volume": 1}}, "rate": 1, "click": 0.5, "split": split,
			"trainer": map[string]any{"from": 0.7, "to": 1, "step": 0.05, "every": 2},
		}})
		return status
	}
	for _, c := range []struct {
		split, track string
		want         int
	}{{"sides", "guitar-sides", 204}, {"", "guitar", 204}, {"lead", "guitar", 204}, {"halves", "guitar", 400}, {"sides", "guitar-lead", 400}} {
		if got := settings(c.split, c.track); got != c.want {
			t.Errorf("settings %v: got %d", c, got)
		}
	}
	// Nobody finds out about the service where it is off.
	for _, path := range []string{"/api/musicai", "/api/musicai/songs/" + job.ID} {
		if status, _, _ := alice.send("GET", path, nil, nil); status != http.StatusNotFound {
			t.Errorf("%s: got %d", path, status)
		}
	}
	if _, session := alice.json("GET", "/api/session", nil); session["music_ai"] != 0.0 {
		t.Errorf("session says %v", session["music_ai"])
	}
}

func startWithService(t *testing.T, mode string) (*app, *musicaitest.Service) {
	service := musicaitest.New(t)
	return start(t, enginetest.New(t, mode), func(config *Config) { config.MusicAI = service.Client() }), service
}

func (c *client) waitLead(id string) jobView {
	c.app.t.Helper()
	for range 200 {
		var job jobView
		_, reply, _ := c.send("GET", "/api/jobs/"+id, nil, nil)
		json.Unmarshal(reply, &job)
		if job.Lead != nil && job.Lead.State != store.Running {
			return job
		}
		time.Sleep(50 * time.Millisecond)
	}
	c.app.t.Fatal("the guitar track was never split")
	return jobView{}
}

func TestLead(t *testing.T) {
	var log bytes.Buffer
	defer slog.SetDefault(slog.Default())
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	a, service := startWithService(t, enginetest.Narrow)
	alice, bob := a.user("alice"), a.user("bob")
	_, job := alice.upload(enginetest.Song(t, "wav"), "a.wav")
	if job = alice.wait(job.ID); job.Unsplit != engine.UnsplitNarrow || len(job.Parts) != 0 {
		t.Errorf("unsplit %q, parts %v", job.Unsplit, job.Parts)
	}
	path, choice := "/api/musicai/songs/"+job.ID, map[string]string{"workflow": musicaitest.Workflow}

	if status, _ := alice.json("POST", path, choice); status != http.StatusConflict {
		t.Errorf("without a key: got %d", status)
	}
	if status, view := alice.json("GET", "/api/musicai", nil); status != 200 || view["key"] != false {
		t.Errorf("before the key: %d %v", status, view)
	}
	if status, view := alice.json("PUT", "/api/musicai/key", map[string]string{"key": "wrong-key"}); status != http.StatusBadGateway || view["error"] != "music_ai_key" {
		t.Errorf("wrong key: %d %v", status, view)
	}
	data, _ := json.Marshal(map[string]string{"key": musicaitest.Key})
	status, reply, header := alice.send("PUT", "/api/musicai/key", bytes.NewReader(data), nil)
	if status != 200 || !strings.Contains(string(reply), musicaitest.Workflow) {
		t.Fatalf("key: %d %s", status, reply)
	}
	cookie := header.Get("Set-Cookie")
	if strings.Contains(cookie, musicaitest.Key) || !strings.Contains(cookie, "HttpOnly") || !strings.Contains(cookie, "SameSite=Strict") || !strings.Contains(cookie, "Path=/api/musicai") {
		t.Errorf("cookie %s", cookie)
	}
	if strings.Contains(string(reply), musicaitest.Key) {
		t.Error("the key was sent back")
	}
	if status, view := alice.json("GET", "/api/musicai", nil); status != 200 || view["key"] != true {
		t.Errorf("after the key: %d %v", status, view)
	}

	// A cookie that was taken from Alice is of no use to Bob, nor is her song.
	stolen := http.Header{"Cookie": {strings.SplitN(cookie, ";", 2)[0]}}
	if _, reply, _ := bob.send("GET", "/api/musicai", nil, stolen); !strings.Contains(string(reply), `"key":false`) {
		t.Errorf("bob with the cookie of alice: %s", reply)
	}
	if status, _ := bob.json("POST", path, choice); status != http.StatusNotFound {
		t.Errorf("bob: got %d", status)
	}
	if status, _ := alice.json("POST", path, map[string]string{"workflow": "../x"}); status != http.StatusBadRequest {
		t.Errorf("strange workflow: got %d", status)
	}

	if status, view := alice.json("POST", path, choice); status != http.StatusAccepted || view["state"] != "running" {
		t.Fatalf("start: %d %v", status, view)
	}
	job = alice.waitLead(job.ID)
	if job.Lead.State != store.Done || partNames(job.Parts) != "guitar-lead guitar-rhythm" {
		t.Fatalf("lead %+v, parts %v", job.Lead, job.Parts)
	}
	for _, file := range []string{"guitar-lead.mp3", "guitar-lead.flac", "guitar-rhythm.mp3", "guitar-rhythm.flac"} {
		if status, data, _ := alice.send("GET", "/api/jobs/"+job.ID+"/stems/"+file, nil, nil); status != 200 || len(data) < 1000 {
			t.Errorf("%s: %d, %d bytes", file, status, len(data))
		}
	}
	// Only the guitar track left the server, and nothing stays at the service.
	guitar, _ := os.ReadFile(filepath.Join(a.server.dir, job.ID, "guitar.flac"))
	if len(guitar) == 0 || !bytes.Equal(service.Uploaded(), guitar) {
		t.Error("something else than the guitar track was sent")
	}
	for range 100 {
		if _, deleted := service.Seen(); len(deleted) > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if started, deleted := service.Seen(); started != 1 || !slices.Equal(deleted, []string{"job-1"}) {
		t.Errorf("started %d, deleted %v", started, deleted)
	}
	if status, _ := alice.json("POST", path, choice); status != http.StatusConflict {
		t.Errorf("again: got %d", status)
	}

	// The key is in no file of the server, and in no log.
	filepath.Walk(a.server.config.DataDir, func(path string, info os.FileInfo, err error) error {
		if err == nil && info.Mode().IsRegular() {
			if data, _ := os.ReadFile(path); bytes.Contains(data, []byte(musicaitest.Key)) {
				t.Errorf("the key is in %s", path)
			}
		}
		return nil
	})
	if info, err := os.Stat(filepath.Join(a.server.config.DataDir, "cookie.key")); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("secret for cookies: %v, %v", info, err)
	}
	if strings.Contains(log.String(), musicaitest.Key) {
		t.Error("the key is in the log")
	}

	// Signing out forgets it.
	_, _, header = alice.send("POST", "/api/logout", nil, nil)
	if !slices.ContainsFunc(header.Values("Set-Cookie"), func(c string) bool {
		return strings.HasPrefix(c, "musicai=;") && strings.Contains(c, "Path=/api/musicai") && strings.Contains(c, "Max-Age=0")
	}) {
		t.Errorf("signing out kept the key: %q", header.Values("Set-Cookie"))
	}
}

// After a failure on our side, another attempt goes on with what was paid for.
func TestLeadGoesOn(t *testing.T) {
	a, service := startWithService(t, enginetest.Works)
	alice := a.user("alice")
	_, job := alice.upload(enginetest.Song(t, "wav"), "a.wav")
	alice.wait(job.ID)
	alice.json("PUT", "/api/musicai/key", map[string]string{"key": musicaitest.Key})
	path, choice := "/api/musicai/songs/"+job.ID, map[string]string{"workflow": musicaitest.Workflow}
	try := func(want string, started int) {
		t.Helper()
		if status, view := alice.json("POST", path, choice); status != http.StatusAccepted {
			t.Fatalf("start: %d %v", status, view)
		}
		job := alice.waitLead(job.ID)
		if got := job.Lead.Error; got != want {
			t.Errorf("got %q, want %q", got, want)
		}
		if n, _ := service.Seen(); n != started {
			t.Errorf("%d jobs were started, want %d", n, started)
		}
	}
	service.Break = func(w http.ResponseWriter, r *http.Request) bool {
		broken := r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/files/")
		if broken {
			w.WriteHeader(http.StatusBadGateway)
		}
		return broken
	}
	try(musicai.Message(musicai.CodeUnreachable), 1)
	service.Break = nil

	// Guests get the parts that exist, but don't learn how the owner's account does.
	_, shared := alice.json("POST", "/api/jobs/"+job.ID+"/share", nil)
	link, _ := shared["link"].(string)
	guest, base := a.user("bob"), "/api/shared/"+link[strings.LastIndex(link, "/")+1:]
	see := func(names string, lead int) {
		t.Helper()
		var job jobView
		_, reply, _ := guest.send("GET", base, nil, nil)
		if err := json.Unmarshal(reply, &job); err != nil || partNames(job.Parts) != names || job.Lead != nil {
			t.Errorf("guest sees %v and %v, %v", job.Parts, job.Lead, err)
		}
		if status, _, _ := guest.send("GET", base+"/stems/guitar-lead.mp3", nil, nil); status != lead {
			t.Errorf("guest: lead guitar %d", status)
		}
	}
	see("guitar-middle guitar-sides", http.StatusNotFound)

	// Junk instead of music, for which another workflow is worth paying.
	service.Answer = []byte("this is not music, sorry")
	try(musicai.Message(musicai.CodeAudio), 1)
	service.Answer, _ = os.ReadFile(enginetest.Song(t, "mp3"))
	try("", 2)
	see("guitar-middle guitar-sides guitar-lead guitar-rhythm", http.StatusOK)
	if entries, _ := os.ReadDir(filepath.Join(a.server.dir, job.ID)); len(entries) != 20 {
		t.Errorf("%d files, want 20", len(entries))
	}
}

func TestDeletedWhileSplitting(t *testing.T) {
	a, service := startWithService(t, enginetest.Works)
	alice := a.user("alice")
	_, job := alice.upload(enginetest.Song(t, "wav"), "a.wav")
	alice.wait(job.ID)
	alice.json("PUT", "/api/musicai/key", map[string]string{"key": musicaitest.Key})
	service.Status = "STARTED" // for ever
	alice.json("POST", "/api/musicai/songs/"+job.ID, map[string]string{"workflow": musicaitest.Workflow})
	until := func(what string, ok func() bool) {
		t.Helper()
		for range 200 {
			if ok() {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Error("waited in vain for", what)
	}
	until("the start", func() bool { n, _ := service.Seen(); return n == 1 })
	time.Sleep(50 * time.Millisecond) // for the ID to arrive
	alice.send("DELETE", "/api/jobs/"+job.ID, nil, nil)
	until("the end at the service", func() bool { _, deleted := service.Seen(); return len(deleted) == 1 })
	until("the end of the files", func() bool { _, err := os.Stat(filepath.Join(a.server.dir, job.ID)); return os.IsNotExist(err) })
}
