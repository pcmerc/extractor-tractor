package web

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pcmerc/extractor-tractor/internal/auth"
	"github.com/pcmerc/extractor-tractor/internal/coach"
	"github.com/pcmerc/extractor-tractor/internal/engine"
	"github.com/pcmerc/extractor-tractor/internal/enginetest"
	"github.com/pcmerc/extractor-tractor/internal/mail"
	"github.com/pcmerc/extractor-tractor/internal/musicaitest"
	"github.com/pcmerc/extractor-tractor/internal/store"
)

func TestMain(m *testing.M) { enginetest.Main(m) }

const password = "plough furrow banjo"

type app struct {
	t      *testing.T
	url    string
	server *Server
	store  *store.Store
	hash   string
}

func start(t *testing.T, backend engine.Backend, change func(*Config)) *app {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	web := httptest.NewUnstartedServer(nil)
	address := "http://" + web.Listener.Addr().String()
	config := Config{
		PublicURL: address, DataDir: dir, Registration: RegistrationInvite, Sharing: SharingAccounts, MaxUpload: 4 << 20, MaxDuration: time.Minute,
		Quota: store.Quota{Active: 2, Stored: 5, Kept: 1, Daily: 5, Queue: 10, KeepFor: time.Hour}, Parallel: 1, CoachDaily: 3,
	}
	if change != nil {
		change(&config)
	}
	server, err := New(config, db, backend)
	if err != nil {
		t.Fatal(err)
	}
	web.Config.Handler = server
	web.Start()
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() { server.Run(ctx); close(stopped) }()
	t.Cleanup(func() { web.Close(); cancel(); <-stopped; db.Close() })
	hash, _ := auth.Hash(t.Context(), password)
	return &app{t, address, server, db, hash}
}

type client struct {
	app *app
	*http.Client
}

func (a *app) client() *client {
	jar, _ := cookiejar.New(nil)
	return &client{a, &http.Client{Jar: jar}}
}

// user creates an account and signs in without going through the limits.
func (a *app) user(name string) *client {
	a.t.Helper()
	user, err := a.store.CreateUser(a.t.Context(), name, a.hash, "")
	if err != nil {
		a.t.Fatal(err)
	}
	secret, _ := a.store.CreateSession(a.t.Context(), user.ID)
	c := a.client()
	base, _ := url.Parse(a.url)
	c.Jar.SetCookies(base, []*http.Cookie{{Name: "session", Value: secret}})
	return c
}

func (c *client) send(method, path string, body io.Reader, header http.Header) (int, []byte, http.Header) {
	c.app.t.Helper()
	request, err := http.NewRequest(method, c.app.url+path, body)
	if err != nil {
		c.app.t.Fatal(err)
	}
	for key, values := range header {
		request.Header[key] = values
	}
	if host := header.Get("Host"); host != "" {
		request.Host = host
	}
	response, err := c.Do(request)
	if err != nil {
		c.app.t.Fatal(err)
	}
	defer response.Body.Close()
	data, _ := io.ReadAll(response.Body)
	return response.StatusCode, data, response.Header
}

func (c *client) json(method, path string, body any) (int, map[string]any) {
	c.app.t.Helper()
	data, _ := json.Marshal(body)
	status, reply, _ := c.send(method, path, bytes.NewReader(data), nil)
	var decoded map[string]any
	json.Unmarshal(reply, &decoded)
	return status, decoded
}

func (c *client) upload(path, name string) (int, jobView) {
	c.app.t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		c.app.t.Fatal(err)
	}
	status, reply, _ := c.send("POST", "/api/jobs?model=6stem&name="+url.QueryEscape(name), bytes.NewReader(data), nil)
	var job jobView
	json.Unmarshal(reply, &job)
	return status, job
}

func (c *client) wait(id string) jobView {
	c.app.t.Helper()
	for range 300 {
		var job jobView
		_, reply, _ := c.send("GET", "/api/jobs/"+id, nil, nil)
		json.Unmarshal(reply, &job)
		if job.State == store.Done || job.State == store.Failed {
			return job
		}
		time.Sleep(100 * time.Millisecond)
	}
	c.app.t.Fatal("job did not finish")
	return jobView{}
}

func TestRegisterAndSignIn(t *testing.T) {
	a := start(t, enginetest.New(t, enginetest.Works), nil)
	invite, _ := a.store.CreateInvite(t.Context(), "", time.Hour)
	c := a.client()
	register := func(name, password, invite string, agreed bool) int {
		status, _ := c.json("POST", "/api/register", map[string]any{"username": name, "password": password, "invite": invite, "agreed": agreed})
		return status
	}
	for name, got := range map[string]int{
		"bad name":      register("a b", password, invite, true),
		"path name":     register("../x", password, invite, true),
		"weak password": register("alice", "password1234", invite, true),
		"not agreed":    register("alice", password, invite, false),
	} {
		if got != http.StatusBadRequest {
			t.Errorf("%s: got %d", name, got)
		}
	}
	if got := register("alice", password, "guess", true); got != http.StatusForbidden {
		t.Errorf("wrong invite: got %d", got)
	}
	if got := register("alice", password, invite, true); got != http.StatusOK {
		t.Fatalf("got %d", got)
	}
	if _, info := c.json("GET", "/api/session", nil); info["user"] != "alice" {
		t.Errorf("got %v", info)
	}
	if got := a.client(); true {
		if status, _ := got.json("POST", "/api/register", map[string]any{"username": "bob", "password": password, "invite": invite, "agreed": true}); status != http.StatusForbidden {
			t.Errorf("invite reused: got %d", status)
		}
	}

	status, _, header := c.send("POST", "/api/logout", nil, nil)
	if status != http.StatusNoContent || !strings.Contains(header.Get("Clear-Site-Data"), "cache") {
		t.Errorf("logout: %d %v", status, header)
	}
	if status, _ := c.json("GET", "/api/jobs", nil); status != http.StatusUnauthorized {
		t.Errorf("after logout: got %d", status)
	}

	missing, reply1 := c.json("POST", "/api/login", map[string]any{"username": "nobody", "password": password})
	wrong, reply2 := c.json("POST", "/api/login", map[string]any{"username": "alice", "password": "x"})
	if missing != http.StatusUnauthorized || wrong != missing || fmt.Sprint(reply1) != fmt.Sprint(reply2) {
		t.Error("sign-in reveals which accounts exist")
	}
	data, _ := json.Marshal(map[string]any{"username": "ALICE", "password": password})
	status, _, header = c.send("POST", "/api/login", bytes.NewReader(data), nil)
	cookie := header.Get("Set-Cookie")
	if status != http.StatusOK || !strings.Contains(cookie, "HttpOnly") || !strings.Contains(cookie, "SameSite=Strict") {
		t.Errorf("got %d, cookie %q", status, cookie)
	}
}

func TestSignInIsThrottled(t *testing.T) {
	a := start(t, enginetest.New(t, enginetest.Works), nil)
	c := a.client()
	throttled := false
	for range 12 {
		// A made-up client address must not help.
		header := http.Header{"X-Forwarded-For": {"203.0.113." + fmt.Sprint(time.Now().UnixNano()%250)}}
		status, _, _ := c.send("POST", "/api/login", strings.NewReader(`{"username":"alice","password":"x"}`), header)
		throttled = throttled || status == http.StatusTooManyRequests
	}
	if !throttled {
		t.Error("guessing was never slowed down")
	}
}

func TestRegistrationModes(t *testing.T) {
	body := map[string]any{"username": "alice", "password": password, "agreed": true}
	for mode, want := range map[string]int{RegistrationOpen: 200, RegistrationClosed: 403, RegistrationInvite: 403} {
		a := start(t, enginetest.New(t, enginetest.Works), func(c *Config) { c.Registration = mode })
		if status, _ := a.client().json("POST", "/api/register", body); status != want {
			t.Errorf("%s: got %d, want %d", mode, status, want)
		}
	}
}

func TestPublicURL(t *testing.T) {
	for address, ok := range map[string]bool{
		"https://stems.example.com": true, "https://stems.example.com/": true, "http://localhost:8080": true, "http://127.0.0.1:8080": true,
		"http://stems.example.com": false, "https://stems.example.com/app": false, "stems.example.com": false, "": false,
	} {
		config := Config{PublicURL: address, DataDir: t.TempDir(), Registration: RegistrationInvite, Sharing: SharingOff}
		if _, err := New(config, nil, nil); (err == nil) != ok {
			t.Errorf("%q: got %v, want ok=%v", address, err, ok)
		}
	}
	config := Config{PublicURL: "https://stems.example.com", DataDir: t.TempDir(), Registration: RegistrationInvite, Sharing: SharingOff}
	s, _ := New(config, nil, nil)
	w := httptest.NewRecorder()
	s.setCookie(w, "x", time.Hour)
	if cookie := w.Header().Get("Set-Cookie"); !strings.HasPrefix(cookie, "__Host-session=x") || !strings.Contains(cookie, "Secure") {
		t.Errorf("cookie %q", cookie)
	}
}

func TestWholeJourney(t *testing.T) {
	a := start(t, enginetest.New(t, enginetest.Works), nil)
	alice, bob := a.user("alice"), a.user("bob")
	song := enginetest.Song(t, "mp3")
	status, job := alice.upload(song, `C:\music\..\Käse/<b>Lied</b>`+"\u202e.mp3")
	if status != http.StatusCreated || job.State != store.Queued {
		t.Fatalf("got %d %+v", status, job)
	}
	job = alice.wait(job.ID)
	if job.State != store.Done || len(job.Stems) != 6 || job.BPM != 120 || job.Key == nil || job.Key.String() != "A minor" || job.Title != "b>" {
		t.Fatalf("got %+v", job)
	}
	if _, err := os.Stat(filepath.Join(a.server.dir, job.ID, "input")); !errors.Is(err, os.ErrNotExist) {
		t.Error("the upload was kept after the job finished")
	}

	base := "/api/jobs/" + job.ID
	status, data, header := alice.send("GET", base+"/stems/drums.mp3", nil, http.Header{"Range": {"bytes=0-99"}})
	if status != http.StatusPartialContent || len(data) != 100 || header.Get("Content-Type") != "audio/mpeg" {
		t.Errorf("range: %d, %d bytes, %v", status, len(data), header)
	}
	status, _, header = alice.send("GET", base+"/stems/drums.flac?download", nil, nil)
	if status != http.StatusOK || !strings.HasPrefix(header.Get("Content-Disposition"), "attachment") {
		t.Errorf("download: %d %v", status, header)
	}
	status, data, _ = alice.send("GET", base+"/archive", nil, nil)
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if status != http.StatusOK || err != nil || len(archive.File) != 8 {
		t.Fatalf("archive: %d %v", status, err)
	}
	for _, file := range archive.File {
		// The only folder is one with a fixed name. The rest comes from the song's title.
		name := strings.TrimPrefix(file.Name, "guitar parts/")
		if !filepath.IsLocal(file.Name) || !filepath.IsLocal(name) || strings.ContainsAny(name, `/\<>`) {
			t.Errorf("unsafe name in archive: %q", file.Name)
		}
	}
	for _, path := range []string{"/stems/../input", "/stems/input", "/stems/input.mp3", "/stems/drums.wav", "/stems/%2e%2e%2f%2e%2e%2fextractor.db", "/stems/.flac"} {
		if status, _, _ := alice.send("GET", base+path, nil, nil); status != http.StatusNotFound {
			t.Errorf("%s: got %d", path, status)
		}
	}

	// Everything of alice's must look like it does not exist to bob.
	for _, target := range []string{"GET " + base, "DELETE " + base, "GET " + base + "/stems/drums.mp3", "GET " + base + "/archive", "GET /api/jobs/nope"} {
		method, path, _ := strings.Cut(target, " ")
		if status, _, _ := bob.send(method, path, nil, nil); status != http.StatusNotFound {
			t.Errorf("bob, %s: got %d", target, status)
		}
	}
	if _, data, _ := bob.send("GET", "/api/jobs", nil, nil); string(bytes.TrimSpace(data)) != "[]" {
		t.Errorf("bob's list: %s", data)
	}

	if status, _, _ := alice.send("DELETE", base, nil, nil); status != http.StatusNoContent {
		t.Errorf("delete: got %d", status)
	}
	if _, err := os.Stat(filepath.Join(a.server.dir, job.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Error("files outlived their job")
	}
}

func TestEveryPrivateRouteNeedsSignIn(t *testing.T) {
	a := startLocalhost(t, func(config *Config) {
		config.MusicAI = musicaitest.New(t).Client()
		config.Mail, _ = mail.New(mail.Config{Server: "smtp://localhost", From: "stems@example.com"})
	})
	open := []string{
		"GET /{$}", "GET /assets/{path...}", "GET /api/session", "POST /api/register", "POST /api/login", "POST /api/login/second", "POST /api/logout",
		"POST /api/reset", "POST /api/reset/check", "POST /api/reset/request", "POST /api/email/check", "POST /api/email/confirm",
	}
	c := a.client()
	private := 0
	for _, pattern := range a.server.patterns {
		if slices.Contains(open, pattern) {
			continue
		}
		private++
		method, path, _ := strings.Cut(pattern, " ")
		path = regexp.MustCompile(`{\w+}`).ReplaceAllString(strings.Replace(path, "{file}", "drums.mp3", 1), "x")
		if status, _, _ := c.send(method, path, strings.NewReader("{}"), nil); status != http.StatusUnauthorized {
			t.Errorf("%s: got %d", pattern, status)
		}
	}
	if private < 40 {
		t.Errorf("found only %d private routes", private)
	}
}

func TestPractice(t *testing.T) {
	a := start(t, enginetest.New(t, enginetest.Works), func(c *Config) { c.Sharing = SharingAnyone })
	alice, bob := a.user("alice"), a.user("bob")
	_, job := alice.upload(enginetest.Song(t, "mp3"), "Song.mp3")
	path := "/api/jobs/" + job.ID
	if status, _ := alice.json("PATCH", path+"/practice", map[string]any{}); status != http.StatusConflict {
		t.Errorf("unfinished song: got %d", status)
	}
	alice.wait(job.ID)

	get := func(c *client, path string) jobView {
		t.Helper()
		var view jobView
		if status, data, _ := c.send("GET", path, nil, nil); status != http.StatusOK || json.Unmarshal(data, &view) != nil {
			t.Fatalf("got %d %s", status, data)
		}
		return view
	}
	if view := get(alice, path); view.Practice != nil || len(view.Beats) != 6 || view.Bars == nil || view.Bars.Beats != 4 || view.Tuning == nil || *view.Tuning != -20 {
		t.Errorf("new song: %+v", view)
	}

	// settings returns valid ones with some values replaced.
	settings := func(change map[string]any) map[string]any {
		player := map[string]any{
			"tracks": []any{map[string]any{"name": "guitar", "mute": true, "solo": false, "volume": 0.5}}, "rate": 0.75, "semitones": -2, "cents": 20,
			"loop": map[string]any{"start": 1, "end": 2.5}, "loopOn": true, "free": true, "loopStep": 3, "beats": 4, "bpm": 120, "tapped": nil, "metronome": true, "click": 0.7,
			"trainer": map[string]any{"from": 0.7, "to": 1, "step": 0.05, "every": 2}, "instrument": "capo3",
			"bars": map[string]any{"count": 3, "ones": []any{0.25, 1.75}, "whole": true}, "onBar": false, "loopBars": 2, "diagrams": "ukulele",
		}
		maps.Copy(player, change)
		return map[string]any{"player": player}
	}
	mark := func(name string, start, end float64) map[string]any {
		return map[string]any{"name": name, "start": start, "end": end}
	}
	if status, reply := alice.json("PATCH", path+"/practice", settings(nil)); status != http.StatusNoContent {
		t.Fatalf("settings: %d %v", status, reply)
	}
	if status, reply := alice.json("PATCH", path+"/practice", map[string]any{"sections": []any{mark(" Solo\n\u202e ", 1, 2)}}); status != http.StatusNoContent {
		t.Fatalf("sections: %d %v", status, reply)
	}
	view := get(alice, path)
	if view.Practice == nil || view.Practice.Player.Rate != 0.75 || view.Practice.Player.Cents != 20 || !view.Practice.Player.Free || view.Practice.Player.LoopStep != 3 || !view.Practice.Player.Tracks[0].Mute || view.Practice.Player.Loop.End != 2.5 || view.Practice.Player.Instrument != "capo3" ||
		view.Practice.Player.LoopBars != 2 || view.Practice.Player.Diagrams != "ukulele" || !reflect.DeepEqual(view.Practice.Player.Bars, &barSettings{3, []float64{0.25, 1.75}, true}) ||
		len(view.Practice.Sections) != 1 || view.Practice.Sections[0] != (section{"Solo", 1, 2}) {
		t.Errorf("got %+v", view.Practice)
	}

	// Nobody else sees them, not even with a link to the song.
	_, reply := alice.json("POST", path+"/share", nil)
	_, secret, _ := strings.Cut(reply["link"].(string), "/#/shared/")
	if view := get(bob, "/api/shared/"+secret); view.Practice != nil || len(view.Beats) != 6 || view.Key == nil || len(view.Chords) != 2 || len(view.Suggested) != 2 || view.Bars == nil {
		t.Errorf("behind the link: %+v", view)
	} else if view.CorrectedBars == nil || view.CorrectedBars.Count != 3 {
		t.Errorf("bars behind the link: %+v, but the owner corrected them", view.CorrectedBars)
	}
	// Bars that the owner counted at another tempo would be wrong for everyone else.
	alice.json("PATCH", path+"/practice", settings(map[string]any{"bpm": 60}))
	if view := get(bob, "/api/shared/"+secret); view.CorrectedBars != nil {
		t.Errorf("bars at another tempo: %+v", view.CorrectedBars)
	}
	alice.json("PATCH", path+"/practice", settings(nil))
	if status, _ := bob.json("PATCH", path+"/practice", settings(nil)); status != http.StatusNotFound {
		t.Errorf("bob: got %d", status)
	}

	bad := map[string]map[string]any{
		"rate":            settings(map[string]any{"rate": 9}),
		"semitones":       settings(map[string]any{"semitones": 13}),
		"cents":           settings(map[string]any{"cents": 51}),
		"loop step":       settings(map[string]any{"loopStep": 17}),
		"loop bars":       settings(map[string]any{"loopBars": 17}),
		"free on bars":    settings(map[string]any{"free": true, "onBar": true}),
		"bar of one":      settings(map[string]any{"bars": map[string]any{"count": 1}}),
		"bar after end":   settings(map[string]any{"bars": map[string]any{"ones": []any{100}}}),
		"bars backwards":  settings(map[string]any{"bars": map[string]any{"ones": []any{2, 1}}}),
		"diagrams":        settings(map[string]any{"diagrams": "<b>"}),
		"half a cent":     settings(map[string]any{"cents": 0.5}),
		"track":           settings(map[string]any{"tracks": []any{map[string]any{"name": "<script>", "volume": 1}}}),
		"volume":          settings(map[string]any{"tracks": []any{map[string]any{"name": "bass", "volume": 2}}}),
		"many tracks":     settings(map[string]any{"tracks": slices.Repeat([]any{map[string]any{"name": "bass", "volume": 1}}, 9)}),
		"loop":            settings(map[string]any{"loop": map[string]any{"start": 2, "end": 1}}),
		"loop after end":  settings(map[string]any{"loop": map[string]any{"start": 2, "end": 100}}),
		"loop on nothing": settings(map[string]any{"loop": nil}),
		"tapped":          settings(map[string]any{"tapped": -1}),
		"trainer":         settings(map[string]any{"trainer": map[string]any{"from": 0.7, "to": 1, "step": 0, "every": 2}}),
		"own recording":   settings(map[string]any{"tracks": []any{map[string]any{"name": "you", "volume": 1}}}),
		"instrument":      settings(map[string]any{"instrument": "<b>"}),
		"unknown":         settings(map[string]any{"note": strings.Repeat("x", 1000)}),
		"no name":         {"sections": []any{mark("\u202e", 1, 2)}},
		"backwards":       {"sections": []any{mark("A", 2, 1)}},
		"too many":        {"sections": slices.Repeat([]any{mark("A", 1, 2)}, 51)},
		"huge":            {"sections": []any{mark(strings.Repeat("x", 70<<10), 1, 2)}},
	}
	for name, body := range bad {
		if status, _ := alice.json("PATCH", path+"/practice", body); status != http.StatusBadRequest {
			t.Errorf("%s: got %d", name, status)
		}
	}
	if after := get(alice, path); !reflect.DeepEqual(after.Practice, view.Practice) {
		t.Errorf("refused changes had an effect: %+v", after.Practice)
	}
	// Removing the last section is possible, and long names are cut.
	alice.json("PATCH", path+"/practice", map[string]any{"sections": []any{mark(strings.Repeat("ü", 100), 0, 1)}})
	if name := get(alice, path).Practice.Sections[0].Name; name != strings.Repeat("ü", 60) {
		t.Errorf("name: %q", name)
	}
	alice.json("PATCH", path+"/practice", map[string]any{"sections": []any{}})
	if view := get(alice, path); len(view.Practice.Sections) != 0 || view.Practice.Player == nil {
		t.Errorf("after removing the last section: %+v", view.Practice)
	}
}

func TestLibrary(t *testing.T) {
	a := start(t, enginetest.New(t, enginetest.Works), nil)
	alice, bob := a.user("alice"), a.user("bob")
	path := enginetest.Song(t, "mp3")
	_, first := alice.upload(path, "track01.mp3")
	alice.wait(first.ID)
	_, second := alice.upload(path, "track02.mp3")
	alice.wait(second.ID)

	song := "/api/jobs/" + first.ID
	if status, reply := alice.json("PATCH", song, map[string]any{"title": " AC/DC –\n\u202eBack in Black.live "}); status != http.StatusOK || reply["title"] != "AC/DC – Back in Black.live" {
		t.Errorf("rename: %d %v", status, reply)
	}
	for body, want := range map[string]int{`{"title":" \u200b "}`: 400, `{}`: 400, `{"title":5}`: 400, `{"title":"x","state":"done"}`: 400} {
		if status, _, _ := alice.send("PATCH", song, strings.NewReader(body), nil); status != want {
			t.Errorf("rename to %s: got %d", body, status)
		}
	}
	if status, _ := bob.json("PATCH", song, map[string]any{"title": "Mine"}); status != http.StatusNotFound {
		t.Errorf("rename someone else's song: got %d", status)
	}

	status, list := alice.json("POST", "/api/setlists", map[string]any{"name": " Friday\tgig ", "songs": []string{second.ID, "nonsense", first.ID}})
	if songs, _ := list["songs"].([]any); status != http.StatusCreated || list["name"] != "Friday gig" || len(songs) != 2 || songs[0] != second.ID {
		t.Fatalf("new setlist: %d %v", status, list)
	}
	setlist := fmt.Sprintf("/api/setlists/%v", list["id"])
	change := map[string]any{"name": "Gig", "songs": []string{first.ID}, "version": list["version"]}
	if status, _ := bob.json("PUT", setlist, change); status != http.StatusNotFound {
		t.Errorf("change someone else's setlist: got %d", status)
	}
	bob.send("DELETE", setlist, nil, nil)
	if status, reply := alice.json("PUT", setlist, change); status != http.StatusOK || reply["name"] != "Gig" || reply["version"] != 2.0 {
		t.Errorf("change: %d %v", status, reply)
	}
	if status, reply := alice.json("PUT", setlist, change); status != http.StatusConflict || reply["error"] != "changed" {
		t.Errorf("change of an old version: %d %v", status, reply)
	}
	for _, body := range []map[string]any{{"name": ""}, {"name": "x", "songs": "y"}, {"name": "x", "songs": make([]string, maxInSetlist+1)}, {"name": "x", "user_id": 2}} {
		if status, _ := alice.json("POST", "/api/setlists", body); status != http.StatusBadRequest {
			t.Errorf("setlist %.40v: got %d", body, status)
		}
	}
	for c, want := range map[*client]string{alice: `"name":"Gig","songs":["` + first.ID + `"]`, bob: "[]"} {
		if _, reply, _ := c.send("GET", "/api/setlists", nil, nil); !strings.Contains(string(reply), want) {
			t.Errorf("got %s, want %s", reply, want)
		}
	}
	if status, _, _ := alice.send("DELETE", setlist, nil, nil); status != http.StatusNoContent {
		t.Errorf("delete: got %d", status)
	}
	if _, reply, _ := alice.send("GET", "/api/setlists", nil, nil); strings.TrimSpace(string(reply)) != "[]" {
		t.Errorf("after deleting: %s", reply)
	}
}

func TestKeep(t *testing.T) {
	a := start(t, enginetest.New(t, enginetest.Works), nil)
	alice := a.user("alice")
	song := enginetest.Song(t, "mp3")
	_, first := alice.upload(song, "First.mp3")
	if status, _ := alice.json("PUT", "/api/jobs/"+first.ID+"/keep", nil); status != http.StatusConflict {
		t.Errorf("unfinished song: got %d", status)
	}
	alice.wait(first.ID)
	_, second := alice.upload(song, "Second.mp3")
	alice.wait(second.ID)

	status, reply := alice.json("PUT", "/api/jobs/"+first.ID+"/keep", nil)
	if _, expires := reply["expires"]; status != http.StatusOK || reply["kept"] != true || expires {
		t.Errorf("keep: %d %v", status, reply)
	}
	if status, reply := alice.json("PUT", "/api/jobs/"+second.ID+"/keep", nil); status != http.StatusTooManyRequests || reply["error"] != "quota" {
		t.Errorf("one too many: %d %v", status, reply)
	}
	status, reply = alice.json("DELETE", "/api/jobs/"+first.ID+"/keep", nil)
	expires, err := time.Parse(time.RFC3339, fmt.Sprint(reply["expires"]))
	if status != http.StatusOK || reply["kept"] != false || err != nil || time.Until(expires) > time.Hour || time.Until(expires) < 50*time.Minute {
		t.Errorf("stop keeping: %d %v %v", status, reply, err)
	}
	if status, _ := alice.json("PUT", "/api/jobs/"+second.ID+"/keep", nil); status != http.StatusOK {
		t.Errorf("keep another one instead: got %d", status)
	}
}

func TestChords(t *testing.T) {
	var question []byte
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		question, _ = io.ReadAll(r.Body)
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(llm.Close)
	a := start(t, enginetest.New(t, enginetest.Works), func(c *Config) {
		var err error
		if c.Coach, err = coach.New(coach.Config{Provider: "openai", URL: llm.URL, Model: "m"}); err != nil {
			t.Fatal(err)
		}
	})
	alice, bob := a.user("alice"), a.user("bob")
	_, job := alice.upload(enginetest.Song(t, "mp3"), "Song.mp3")
	own := "/api/jobs/" + job.ID
	chord := func(start float64, root int, kind string) map[string]any {
		return map[string]any{"start": start, "root": root, "kind": kind}
	}
	body := func(version int, key any, chords ...any) map[string]any {
		return map[string]any{"version": version, "key": key, "chords": chords}
	}
	eMinor := map[string]any{"root": 4, "minor": true}
	good := body(0, eMinor, chord(0, 4, "min"), chord(1.5, 11, "min7b5"))
	if status, _ := alice.json("PUT", own+"/chords", good); status != http.StatusConflict {
		t.Errorf("unfinished song: got %d", status)
	}
	before := alice.wait(job.ID)

	for name, bad := range map[string]map[string]any{
		"no key":       body(0, nil, chord(0, 4, "min")),
		"wrong key":    body(0, map[string]any{"root": 12}, chord(0, 4, "min")),
		"no chords":    body(0, eMinor),
		"wrong root":   body(0, eMinor, chord(0, -1, "min")),
		"wrong kind":   body(0, eMinor, chord(0, 4, "<script>")),
		"backwards":    body(0, eMinor, chord(1, 4, "min"), chord(1, 5, "maj")),
		"before":       body(0, eMinor, chord(-1, 4, "min")),
		"after":        body(0, eMinor, chord(0, 4, "min"), chord(500, 4, "min")),
		"unknown":      {"version": 0, "key": eMinor, "chords": []any{chord(0, 4, "min")}, "note": "x"},
		"extra":        body(0, eMinor, map[string]any{"start": 0, "root": 4, "kind": "min", "text": "x"}),
		"too many":     body(0, eMinor, slices.Repeat([]any{chord(0, 4, "min")}, maxChords+1)...),
		"far too many": body(0, eMinor, slices.Repeat([]any{chord(0, 4, "min")}, 5*maxChords)...),
	} {
		if status, _ := alice.json("PUT", own+"/chords", bad); status != http.StatusBadRequest {
			t.Errorf("%s: got %d", name, status)
		}
	}
	if view := alice.wait(job.ID); !reflect.DeepEqual(view, before) || view.Corrected {
		t.Errorf("refused changes had an effect: %+v", view)
	}

	if status, reply := alice.json("PUT", own+"/chords", good); status != http.StatusOK || reply["version"] != 1.0 {
		t.Fatalf("got %d %v", status, reply)
	}
	if status, reply := alice.json("PUT", own+"/chords", body(0, eMinor, chord(0, 0, "maj"))); status != http.StatusConflict || reply["error"] != "changed" {
		t.Errorf("out of date: %d %v", status, reply)
	}
	// The owner, the library, people behind a link and the coach all get them.
	_, reply := alice.json("POST", own+"/share", nil)
	_, secret, _ := strings.Cut(reply["link"].(string), "/#/shared/")
	for who, get := range map[string]func() []byte{
		"alice": func() []byte { _, data, _ := alice.send("GET", own, nil, nil); return data },
		"bob":   func() []byte { _, data, _ := bob.send("GET", "/api/shared/"+secret, nil, nil); return data },
	} {
		var view jobView
		if json.Unmarshal(get(), &view); !view.Corrected || view.Key.String() != "E minor" || len(view.Chords) != 2 || view.Chords[1].Kind != "min7b5" {
			t.Errorf("%s: %+v", who, view)
		}
	}
	var list []jobView
	if _, data, _ := alice.send("GET", "/api/jobs", nil, nil); json.Unmarshal(data, &list) != nil || list[0].Key.String() != "E minor" {
		t.Errorf("library: %s", data)
	}
	alice.json("POST", own+"/coach", map[string]any{
		"messages": []any{map[string]any{"role": "user", "content": "Which chords?"}}, "practice": map[string]any{"speed": 1},
	})
	if !strings.Contains(string(question), "corrected key: E minor") || !strings.Contains(string(question), "0:00 Em, 0:01 Bm7♭5") {
		t.Errorf("coach: %s", question)
	}

	status, reply := alice.json("DELETE", own+"/chords", nil)
	if chords, _ := reply["chords"].([]any); status != http.StatusOK || reply["version"] != 2.0 || len(chords) != len(before.Chords) {
		t.Errorf("back to the estimates: %d %v", status, reply)
	}
	if view := alice.wait(job.ID); view.Corrected || !reflect.DeepEqual(view.Chords, before.Chords) || !reflect.DeepEqual(view.Key, before.Key) {
		t.Errorf("after going back: %+v", view)
	}
}

func TestSharing(t *testing.T) {
	for _, mode := range []string{SharingAccounts, SharingAnyone, SharingOff} {
		t.Run(mode, func(t *testing.T) {
			a := start(t, enginetest.New(t, enginetest.Works), func(c *Config) { c.Sharing = mode })
			alice, bob, visitor := a.user("alice"), a.user("bob"), a.client()
			_, job := alice.upload(enginetest.Song(t, "mp3"), "Song.mp3")
			own := "/api/jobs/" + job.ID
			if status, _ := alice.json("POST", own+"/share", nil); mode != SharingOff && status != http.StatusConflict {
				t.Errorf("sharing an unfinished song: got %d", status)
			}
			alice.wait(job.ID)

			// share makes a link and returns the API path that it leads to.
			share := func() string {
				t.Helper()
				status, reply := alice.json("POST", own+"/share", nil)
				link, _ := reply["link"].(string)
				secret, ok := strings.CutPrefix(link, a.url+"/#/shared/")
				if status != http.StatusCreated || !ok || len(secret) < 40 {
					t.Fatalf("share: %d %v", status, reply)
				}
				return "/api/shared/" + secret
			}
			// expect checks every way to use a link.
			expect := func(what string, c *client, link string, want int) {
				t.Helper()
				for _, path := range []string{"", "/stems/drums.mp3", "/stems/drums.flac?download", "/archive"} {
					if status, _, _ := c.send("GET", link+path, nil, nil); status != want {
						t.Errorf("%s%s: got %d, want %d", what, path, status, want)
					}
				}
			}
			if mode == SharingOff {
				if status, _ := alice.json("POST", own+"/share", nil); status != http.StatusNotFound {
					t.Errorf("share: got %d", status)
				}
				secret, err := a.store.Share(t.Context(), 1, job.ID) // from before it was turned off
				if err != nil {
					t.Fatal(err)
				}
				expect("old link", bob, "/api/shared/"+secret, http.StatusNotFound)
				if view := alice.wait(job.ID); view.Shared {
					t.Error("the song still says that it is shared")
				}
				return
			}

			if status, _ := bob.json("POST", own+"/share", nil); status != http.StatusNotFound {
				t.Errorf("bob shares alice's song: got %d", status)
			}
			first := share()
			expect("bob", bob, first, http.StatusOK)
			if mode == SharingAnyone {
				expect("visitor", visitor, first, http.StatusOK)
			} else {
				expect("visitor", visitor, first, http.StatusUnauthorized)
			}
			expect("wrong link", bob, "/api/shared/nope", http.StatusNotFound)
			expect("job ID as link", bob, "/api/shared/"+job.ID, http.StatusNotFound)
			// The link opens the song but gives no other rights over it.
			for _, target := range []string{"GET " + own, "DELETE " + own, "DELETE " + first, "POST " + own + "/coach", "POST " + first + "/coach", "POST " + first + "/share", "PATCH " + own + "/practice", "PATCH " + first + "/practice",
				"PUT " + own + "/keep", "DELETE " + own + "/keep", "PUT " + first + "/keep", "PUT " + own + "/chords", "DELETE " + own + "/chords", "PUT " + first + "/chords"} {
				method, path, _ := strings.Cut(target, " ")
				if status, _, _ := bob.send(method, path, strings.NewReader("{}"), nil); status < 400 {
					t.Errorf("bob, %s: got %d", target, status)
				}
			}
			bob.send("DELETE", own+"/share", nil, nil)
			expect("after bob tried to end it", bob, first, http.StatusOK)

			second := share()
			expect("replaced link", bob, first, http.StatusNotFound)
			expect("new link", bob, second, http.StatusOK)
			var view jobView
			if _, data, _ := alice.send("GET", own, nil, nil); json.Unmarshal(data, &view) != nil || !view.Shared {
				t.Errorf("alice doesn't see that her song is shared: %s", data)
			}
			if status, _, _ := alice.send("DELETE", own+"/share", nil, nil); status != http.StatusNoContent {
				t.Errorf("stop sharing: got %d", status)
			}
			expect("ended link", bob, second, http.StatusNotFound)

			third := share()
			if err := a.store.SetDisabled(t.Context(), 1, true); err != nil {
				t.Fatal(err)
			}
			expect("link of a blocked user", bob, third, http.StatusNotFound)
			a.store.SetDisabled(t.Context(), 1, false)
			expect("unblocked", bob, third, http.StatusOK)
			if err := a.store.DeleteJob(t.Context(), 1, job.ID); err != nil {
				t.Fatal(err)
			}
			expect("deleted song", bob, third, http.StatusNotFound)
		})
	}
}

func TestOtherSitesAndHosts(t *testing.T) {
	a := start(t, enginetest.New(t, enginetest.Works), nil)
	alice := a.user("alice")
	for _, header := range []http.Header{
		{"Sec-Fetch-Site": {"cross-site"}}, {"Sec-Fetch-Site": {"same-site"}}, {"Origin": {"https://evil.example"}}, {"Origin": {"null"}},
	} {
		if status, _, _ := alice.send("POST", "/api/logout", nil, header); status != http.StatusForbidden {
			t.Errorf("%v: got %d", header, status)
		}
	}
	if status, _, _ := alice.send("GET", "/api/jobs", nil, http.Header{"Host": {"evil.example"}}); status != http.StatusMisdirectedRequest {
		t.Errorf("foreign host: got %d", status)
	}
	if status, _, _ := alice.send("POST", "/api/logout", nil, http.Header{"Origin": {a.url}, "Sec-Fetch-Site": {"same-origin"}}); status != http.StatusNoContent {
		t.Errorf("own page: got %d", status)
	}
	_, _, header := alice.send("GET", "/", nil, nil)
	if policy := header.Get("Permissions-Policy"); !strings.Contains(policy, "microphone=(self)") || !strings.Contains(policy, "camera=()") {
		t.Errorf("weak permissions policy: %q", policy)
	}
	if csp := header.Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'none'") || strings.Contains(csp, "unsafe-inline") {
		t.Errorf("policy %q", csp)
	}
}

func TestUploadLimits(t *testing.T) {
	a := start(t, enginetest.New(t, enginetest.Hangs), nil)
	alice := a.user("alice")
	song := enginetest.Song(t, "wav")
	junk := filepath.Join(t.TempDir(), "x")
	os.WriteFile(junk, []byte("#EXTM3U\nfile:///etc/passwd\n"), 0o600)
	if status, _ := alice.upload(junk, "x.mp3"); status != http.StatusUnsupportedMediaType {
		t.Errorf("playlist: got %d", status)
	}
	large := append([]byte("fLaC"), make([]byte, 5<<20)...)
	if status, _, _ := alice.send("POST", "/api/jobs?model=6stem", bytes.NewReader(large), nil); status != http.StatusRequestEntityTooLarge {
		t.Errorf("large: got %d", status)
	}
	// Without a declared length, the limit has to act while reading.
	if status, _, _ := alice.send("POST", "/api/jobs?model=6stem", io.MultiReader(bytes.NewReader(large)), nil); status != http.StatusRequestEntityTooLarge {
		t.Errorf("large, no length: got %d", status)
	}
	if status, _, _ := alice.send("POST", "/api/jobs?model=evil", strings.NewReader("fLaC"), nil); status != http.StatusBadRequest {
		t.Errorf("model: got %d", status)
	}
	var ids []string
	for i, want := range []int{201, 201, 429} {
		status, job := alice.upload(song, "a.wav")
		if status != want {
			t.Errorf("upload %d: got %d, want %d", i, status, want)
		}
		ids = append(ids, job.ID)
	}
	// The page waits when it hears "busy", and gives up when it hears "quota".
	if _, reply := alice.json("POST", "/api/jobs?model=6stem", nil); reply["error"] != "busy" {
		t.Errorf("too many at once: %v", reply)
	}
	// Nothing may stay behind from refused uploads.
	if entries, _ := os.ReadDir(a.server.dir); len(entries) != 2 {
		t.Errorf("got %d job directories, want 2", len(entries))
	}
	// Deleting a running job stops the work.
	for _, id := range ids[:2] {
		alice.send("DELETE", "/api/jobs/"+id, nil, nil)
	}
	for range 100 {
		a.server.mu.Lock()
		n := len(a.server.running)
		a.server.mu.Unlock()
		if n == 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if entries, _ := os.ReadDir(a.server.dir); len(entries) != 0 {
		t.Errorf("%d directories left", len(entries))
	}
}

func TestFailedJobHidesDetails(t *testing.T) {
	a := start(t, enginetest.New(t, enginetest.Fails), nil)
	alice := a.user("alice")
	_, job := alice.upload(enginetest.Song(t, "wav"), "a.wav")
	if job = alice.wait(job.ID); job.State != store.Failed || job.Error != engine.Message(engine.CodeFailed) {
		t.Errorf("got %+v", job)
	}
}

func TestAccountChanges(t *testing.T) {
	a := start(t, enginetest.New(t, enginetest.Works), nil)
	alice := a.user("alice")
	_, job := alice.upload(enginetest.Song(t, "wav"), "a.wav")
	alice.wait(job.ID)
	if status, _ := alice.json("POST", "/api/account/password", map[string]any{"current": "wrong", "new": "banjo plough furrow"}); status != http.StatusForbidden {
		t.Errorf("wrong password: got %d", status)
	}
	if status, _ := alice.json("POST", "/api/account/password", map[string]any{"current": password, "new": "banjo plough furrow"}); status != http.StatusNoContent {
		t.Errorf("change: got %d", status)
	}
	if status, _ := alice.json("POST", "/api/account/delete", map[string]any{"password": password}); status != http.StatusForbidden {
		t.Errorf("old password: got %d", status)
	}
	if status, _ := alice.json("POST", "/api/account/delete", map[string]any{"password": "banjo plough furrow"}); status != http.StatusNoContent {
		t.Errorf("delete: got %d", status)
	}
	if users, _ := a.store.Users(t.Context()); len(users) != 0 {
		t.Error("account still exists")
	}
	if entries, _ := os.ReadDir(a.server.dir); len(entries) != 0 {
		t.Error("recordings outlived the account")
	}
}

func TestCoach(t *testing.T) {
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `data: {"choices":[{"delta":{"content":"<b>Slow</b> down."}}]}`+"\n\ndata: [DONE]\n\n")
	}))
	defer model.Close()
	c, err := coach.New(coach.Config{Provider: "openai", URL: model.URL, Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	a := start(t, enginetest.New(t, enginetest.Works), func(config *Config) { config.Coach = c })
	alice, bob := a.user("alice"), a.user("bob")
	_, job := alice.upload(enginetest.Song(t, "wav"), "a.wav")
	alice.wait(job.ID)
	path := "/api/jobs/" + job.ID + "/coach"
	question := `{"messages":[{"role":"user","content":"Help"}],"practice":{"speed":1}}`
	if status, _, _ := bob.send("POST", path, strings.NewReader(question), nil); status != http.StatusNotFound {
		t.Errorf("bob: got %d", status)
	}
	if status, _, _ := alice.send("POST", path, strings.NewReader(`{"messages":[{"role":"system","content":"x"}],"practice":{"speed":1}}`), nil); status != http.StatusBadRequest {
		t.Errorf("system role: got %d", status)
	}
	for i, want := range []int{200, 200, 200, 429} {
		status, data, _ := alice.send("POST", path, strings.NewReader(question), nil)
		if status != want {
			t.Errorf("question %d: got %d", i, status)
		}
		if status == 200 && !strings.Contains(string(data), `down."}`) {
			t.Errorf("got %s", data)
		}
	}

	off := start(t, enginetest.New(t, enginetest.Works), nil).user("alice")
	if status, _, _ := off.send("POST", path, strings.NewReader(question), nil); status != http.StatusNotFound {
		t.Errorf("coach off: got %d", status)
	}
}

func TestSweep(t *testing.T) {
	a := start(t, enginetest.New(t, enginetest.Works), nil)
	old, fresh := filepath.Join(a.server.dir, "OLD"), filepath.Join(a.server.dir, "FRESH")
	os.Mkdir(old, 0o700)
	os.Mkdir(fresh, 0o700)
	os.Chtimes(old, time.Now(), time.Now().Add(-2*time.Hour))
	a.server.sweep(t.Context())
	if _, err := os.Stat(old); err == nil {
		t.Error("leftover files were kept")
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Error("an upload in progress was removed")
	}
}

func TestClientIP(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	for _, c := range []struct{ peer, forwarded, want string }{
		{"203.0.113.9:1", "1.2.3.4", "203.0.113.9"},
		{"10.0.0.2:1", "1.2.3.4", "1.2.3.4"},
		{"10.0.0.2:1", "9.9.9.9, 1.2.3.4", "1.2.3.4"},
		{"10.0.0.2:1", "9.9.9.9, 1.2.3.4, 10.0.0.3", "1.2.3.4"},
		{"10.0.0.2:1", "junk", "10.0.0.2"},
		{"10.0.0.2:1", "", "10.0.0.2"},
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = c.peer
		r.Header.Set("X-Forwarded-For", c.forwarded)
		if got := clientIP(r, trusted).String(); got != c.want {
			t.Errorf("%+v: got %s", c, got)
		}
	}
	if a, b := limitKey(netip.MustParseAddr("2001:db8::1")), limitKey(netip.MustParseAddr("2001:db8::ffff")); a != b {
		t.Error("one IPv6 network has several keys")
	}
}

func TestCleanTitle(t *testing.T) {
	for in, want := range map[string]string{
		"song.mp3": "song", "../../etc/passwd": "passwd", `a\b\c.wav`: "c", "": "Untitled", ".mp3": "Untitled",
		"a\x00b\r\nSet-Cookie: x": "a b Set-Cookie: x", "Mr. Blue Sky": "Mr. Blue Sky", "\xff\xfe": "Untitled",
	} {
		if got := cleanTitle(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
	if got := fileName(`..a/b:c"d`); got != "a_b_c_d" {
		t.Errorf("got %q", got)
	}
}

func TestRequestsAreLimited(t *testing.T) {
	a := start(t, enginetest.New(t, enginetest.Works), nil)
	c := a.client()
	began := time.Now()
	// send returns how many of the requests were let through.
	send := func(path string, times int) (passed int) {
		for range times {
			switch status, _, _ := c.send("GET", path, nil, nil); status {
			case http.StatusOK:
				passed++
			case http.StatusTooManyRequests:
			default:
				t.Fatalf("%s: got %d", path, status)
			}
		}
		return passed
	}
	// Requests are let through again bit by bit, also while the test runs. So any single
	// one can pass, but not more of them than this.
	most := func(l *limiter) int { return l.burst + int(time.Since(began)/l.every) + 1 }

	// A band that opens the page at once, behind one address.
	files := send("/assets/app.js", 300)
	if files != 300 {
		t.Errorf("files: %d of 300 passed", files)
	}
	others := send("/api/session", 1)
	if others != 1 {
		t.Error("after many files, nothing else passed")
	}
	others += send("/api/session", 200)
	if limit := most(a.server.perIP); others < a.server.perIP.burst || others > limit || others == 201 {
		t.Errorf("%d of 201 requests passed, want at most %d", others, limit)
	}
	files += send("/assets/app.js", 1200)
	if limit := most(a.server.files); files < a.server.files.burst || files > limit || files == 1500 {
		t.Errorf("%d of 1500 files passed, want at most %d", files, limit)
	}
}

// restarting is an engine that is away at first, and restarts during its first songs.
type restarting struct {
	engine.Backend
	away     *atomic.Bool
	restarts *atomic.Int32
}

func (e restarting) Check(ctx context.Context) error {
	if e.away.Load() {
		return &engine.Error{Code: engine.CodeUnreachable}
	}
	return e.Backend.Check(ctx)
}

func (e restarting) Separate(ctx context.Context, req engine.Request, progress func(engine.Progress)) (engine.Result, error) {
	if e.restarts.Add(-1) >= 0 {
		return engine.Result{}, &engine.Error{Code: engine.CodeInterrupted}
	}
	return e.Backend.Separate(ctx, req, progress)
}

func TestEngineThatComesAndGoes(t *testing.T) {
	var away atomic.Bool
	var restarts atomic.Int32
	away.Store(true)
	restarts.Store(1)
	a := start(t, restarting{enginetest.New(t, enginetest.Works), &away, &restarts}, func(c *Config) { c.retry = 20 * time.Millisecond })
	alice := a.user("alice")
	song := enginetest.Song(t, "mp3")
	_, job := alice.upload(song, "song.mp3")
	time.Sleep(200 * time.Millisecond)
	if view := alice.song(job.ID); view.State != store.Queued || !view.Away {
		t.Errorf("without an engine: %+v", view)
	}
	away.Store(false)
	if view := alice.wait(job.ID); view.State != store.Done || view.Away {
		t.Errorf("after one restart: %+v", view)
	}
	// It could be the song that makes the engine restart, so that isn't tried forever.
	restarts.Store(store.MaxAttempts)
	_, job = alice.upload(song, "song.mp3")
	if view := alice.wait(job.ID); view.State != store.Failed || view.Error == "" {
		t.Errorf("after many restarts: %+v", view)
	}
}
