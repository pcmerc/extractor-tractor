package engine_test

import (
	"context"
	"errors"
	"io"
	"maps"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pcmerc/extractor-tractor/internal/catalog"
	"github.com/pcmerc/extractor-tractor/internal/engine"
	"github.com/pcmerc/extractor-tractor/internal/enginetest"
	"github.com/pcmerc/extractor-tractor/internal/media"
)

func TestMain(m *testing.M) { enginetest.Main(m) }

const token = "0123456789abcdef0123456789abcdef"

func request(t *testing.T, input string) engine.Request {
	model, _ := catalog.Find(catalog.Default)
	flac, _ := media.FindFormat("flac")
	mp3, _ := media.FindFormat("mp3")
	return engine.Request{Input: input, OutDir: t.TempDir(), Model: model, Formats: []media.Format{flac, mp3}, MaxDuration: time.Minute}
}

func serve(t *testing.T, backend engine.Backend, limits engine.ServerLimits) (*httptest.Server, string) {
	t.Helper()
	dir := t.TempDir()
	if limits.MaxUpload == 0 {
		limits.MaxUpload = 10 << 20
	}
	if limits.MaxJobs == 0 {
		limits.MaxJobs = 2
	}
	if limits.Abandoned == 0 {
		limits.Abandoned = time.Minute
	}
	limits.MaxDuration = time.Minute
	server, err := engine.NewServer(backend, token, dir, limits)
	if err != nil {
		t.Fatal(err)
	}
	web := httptest.NewServer(server.Handler())
	t.Cleanup(func() { web.Close(); server.Close() })
	return web, dir
}

// Both kinds of backend must behave the same.
func backends(t *testing.T, mode string) map[string]engine.Backend {
	t.Helper()
	local := enginetest.New(t, mode)
	web, _ := serve(t, local, engine.ServerLimits{})
	remote, err := engine.NewRemote(web.URL, token, false)
	if err != nil {
		t.Fatal(err)
	}
	return map[string]engine.Backend{"local": local, "remote": remote}
}

func TestSeparate(t *testing.T) {
	for name, backend := range backends(t, enginetest.Works) {
		t.Run(name, func(t *testing.T) {
			req := request(t, enginetest.Song(t, "mp3"))
			var stages []string
			result, err := backend.Separate(t.Context(), req, func(p engine.Progress) {
				if len(stages) == 0 || stages[len(stages)-1] != p.Stage {
					stages = append(stages, p.Stage)
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			if result.BPM != 120 || result.FirstBeat != 0.25 || len(result.Beats) != 6 || result.Bars == nil || result.Bars.Beats != 4 || result.Key == nil || len(result.Chords) != 2 || len(result.Stems) != 6 || len(result.Parts) != 2 || result.Seconds < 2.9 {
				t.Errorf("unexpected result %+v", result)
			}
			entries, _ := os.ReadDir(req.OutDir)
			if len(entries) != 16 {
				t.Errorf("got %d files, want 16", len(entries))
			}
			for _, entry := range entries {
				if info, _ := entry.Info(); info.Size() < 1000 {
					t.Errorf("%s is only %d bytes", entry.Name(), info.Size())
				}
			}
			if len(stages) < 3 {
				t.Errorf("too little progress: %v", stages)
			}
		})
	}
}

// Installations from before there were bars still separate songs.
func TestWithoutBars(t *testing.T) {
	local := enginetest.New(t, enginetest.Works)
	if local.LacksBars() {
		t.Error("a complete engine says that it lacks bars")
	}
	if err := os.Remove(filepath.Join(local.ModelDir, catalog.Bars.Files[0].Name)); err != nil {
		t.Fatal(err)
	}
	if !local.LacksBars() || local.Check(t.Context()) != nil {
		t.Error("an engine that only lacks bars should say so, and work")
	}
	req := request(t, enginetest.Song(t, "mp3"))
	result, err := local.Separate(t.Context(), req, func(engine.Progress) {})
	if err != nil || result.Bars != nil || len(result.Beats) == 0 || result.Analysis >= engine.Analysis {
		t.Errorf("got %+v, %v", result, err)
	}
}

// tracks separates a song and returns its stems.
func tracks(t *testing.T, req engine.Request) map[string]string {
	t.Helper()
	req.Formats = req.Formats[:1]
	if _, err := enginetest.New(t, enginetest.Narrow).Separate(t.Context(), req, func(engine.Progress) {}); err != nil {
		t.Fatal(err)
	}
	paths := map[string]string{}
	for _, stem := range req.Model.Stems {
		paths[stem] = filepath.Join(req.OutDir, stem+"."+req.Formats[0].Ext)
	}
	return paths
}

// A song from an older engine gets what is new, and its stems stay as they are.
func TestUpdate(t *testing.T) {
	song := request(t, enginetest.Song(t, "mp3"))
	stems := tracks(t, song)
	for name, backend := range backends(t, enginetest.Works) {
		t.Run(name, func(t *testing.T) {
			req := engine.UpdateRequest{Tracks: stems, OutDir: t.TempDir(), Model: song.Model, Formats: song.Formats, MaxDuration: song.MaxDuration}
			stages := map[string]bool{}
			result, err := backend.Update(t.Context(), req, func(p engine.Progress) {
				stages[p.Stage] = true
				if p.Fraction < 0 || p.Fraction > 1 {
					t.Errorf("progress %+v", p)
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			if result.Analysis != engine.Analysis || result.Tuning == nil || len(result.Parts) != 2 || len(result.Stems) != 6 || result.Seconds < 2.9 {
				t.Errorf("unexpected result %+v", result)
			}
			var files []string
			entries, _ := os.ReadDir(req.OutDir)
			for _, entry := range entries {
				files = append(files, entry.Name())
			}
			if !slices.Equal(files, []string{"guitar-middle.flac", "guitar-middle.mp3", "guitar-sides.flac", "guitar-sides.mp3"}) {
				t.Errorf("got %q", files)
			}
			if !stages[engine.StageDecoding] && name == "local" || !stages[engine.StageSending] && name == "remote" {
				t.Errorf("stages %v", stages)
			}

			// Tracks that are missing, damaged or something else entirely.
			junk := filepath.Join(t.TempDir(), "junk")
			os.WriteFile(junk, []byte("this is not music, sorry"), 0o600)
			for want, change := range map[string]map[string]string{engine.CodeUnsupported: {"bass": junk}, engine.CodeFailed: {"bass": ""}} {
				req.Tracks = maps.Clone(stems)
				maps.Copy(req.Tracks, change)
				if _, err := backend.Update(t.Context(), req, func(engine.Progress) {}); engine.Code(err) != want {
					t.Errorf("got %v, want %s", err, want)
				}
			}
			req.Tracks, req.MaxDuration = stems, time.Second
			if _, err := backend.Update(t.Context(), req, func(engine.Progress) {}); name == "local" && engine.Code(err) != engine.CodeTooLong {
				t.Errorf("too long: %v", err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if _, err := backend.Update(ctx, req, func(engine.Progress) {}); !errors.Is(err, context.Canceled) {
				t.Errorf("cancelled: %v", err)
			}
		})
	}
}

// Older engines don't know about updates.
func TestUpdateWithOlderEngine(t *testing.T) {
	song := request(t, enginetest.Song(t, "mp3"))
	web := httptest.NewServer(http.NewServeMux())
	defer web.Close()
	remote, err := engine.NewRemote(web.URL, token, false)
	if err != nil {
		t.Fatal(err)
	}
	req := engine.UpdateRequest{Tracks: tracks(t, song), OutDir: t.TempDir(), Model: song.Model, Formats: song.Formats, MaxDuration: song.MaxDuration}
	if _, err := remote.Update(t.Context(), req, func(engine.Progress) {}); engine.Code(err) != engine.CodeOutdated {
		t.Errorf("got %v", err)
	}
}

// The guitar track of some songs can't be split, and models without one never say
// anything about it.
func TestUnsplitGuitar(t *testing.T) {
	small, _ := catalog.Find("4stem")
	for name, backend := range backends(t, enginetest.Narrow) {
		req := request(t, enginetest.Song(t, "wav"))
		if result, err := backend.Separate(t.Context(), req, func(engine.Progress) {}); err != nil || len(result.Parts) != 0 || result.Unsplit != engine.UnsplitNarrow {
			t.Errorf("%s: %+v, %v", name, result, err)
		}
		req.Model, req.OutDir = small, t.TempDir()
		if result, err := backend.Separate(t.Context(), req, func(engine.Progress) {}); err != nil || len(result.Parts) != 0 || result.Unsplit != "" {
			t.Errorf("%s with 4 stems: %+v, %v", name, result, err)
		}
	}
}

// Converting a file needs no model, and doesn't wait for one.
func TestPlain(t *testing.T) {
	for name, backend := range backends(t, enginetest.Fails) {
		req := request(t, enginetest.Song(t, "mp3"))
		req.Model = engine.Plain
		result, err := backend.Separate(t.Context(), req, func(engine.Progress) {})
		if err != nil || result.Seconds < 2.9 {
			t.Errorf("%s: %+v, %v", name, result, err)
		}
		for _, file := range []string{"track.flac", "track.mp3"} {
			if info, err := os.Stat(filepath.Join(req.OutDir, file)); err != nil || info.Size() < 1000 {
				t.Errorf("%s: %s is missing or too short: %v", name, file, err)
			}
		}
		junk := filepath.Join(t.TempDir(), "junk")
		os.WriteFile(junk, []byte("this is not music, sorry"), 0o600)
		req.Input = junk
		if _, err := backend.Separate(t.Context(), req, func(engine.Progress) {}); engine.Code(err) != engine.CodeUnsupported {
			t.Errorf("%s: junk gave %v", name, err)
		}
	}
}

func TestFailures(t *testing.T) {
	junk := filepath.Join(t.TempDir(), "junk.mp3")
	os.WriteFile(junk, []byte("this is not music, sorry"), 0o600)
	song := enginetest.Song(t, "wav")
	for _, c := range []struct{ mode, input, want string }{
		{enginetest.Works, junk, engine.CodeUnsupported},
		{enginetest.Fails, song, engine.CodeFailed},
		{enginetest.OOM, song, engine.CodeMemory},
		{enginetest.Lies, song, engine.CodeFailed},
	} {
		for name, backend := range backends(t, c.mode) {
			_, err := backend.Separate(t.Context(), request(t, c.input), func(engine.Progress) {})
			if engine.Code(err) != c.want || err == nil {
				t.Errorf("%s %s: got %v, want %s", c.mode, name, err, c.want)
			}
			if strings.Contains(engine.Message(engine.Code(err)), "secret") {
				t.Error("internal detail in user message")
			}
		}
	}
}

// Whatever goes wrong on a GPU, the processor can still do it.
func TestFailingGPU(t *testing.T) {
	song := enginetest.Song(t, "wav")
	local := enginetest.New(t, enginetest.GPUCrashes)
	if _, err := local.Separate(t.Context(), request(t, song), func(engine.Progress) {}); err != nil {
		t.Errorf("no second attempt on the processor: %v", err)
	}
	local.Device = "cuda"
	if _, err := local.Separate(t.Context(), request(t, song), func(engine.Progress) {}); err == nil {
		t.Error("a GPU that was asked for was replaced silently")
	}
}

func TestFindDevice(t *testing.T) {
	device, problems, err := enginetest.New(t, enginetest.GPU).FindDevice(t.Context())
	if err != nil || device != "Fake GPU for auto" || len(problems) != 1 || problems[0] != "Old GPU: too old" {
		t.Errorf("got %q, %q, %v", device, problems, err)
	}
	device, problems, err = enginetest.New(t, enginetest.GPUCrashes).FindDevice(t.Context())
	if err != nil || device != "Fake GPU for cpu" || len(problems) != 1 || !strings.Contains(problems[0], "failed") {
		t.Errorf("after a crash: %q, %q, %v", device, problems, err)
	}
	local := enginetest.New(t, enginetest.Works)
	local.Python = "/nowhere/python"
	if _, _, err := local.FindDevice(t.Context()); engine.Code(err) != engine.CodeNotReady {
		t.Errorf("without Python: %v", err)
	}
}

func TestCompiledCodeIsKeptPrivately(t *testing.T) {
	local := enginetest.New(t, enginetest.Works)
	info, err := os.Stat(local.CacheDir)
	if err != nil || filepath.Dir(local.CacheDir) != local.ModelDir || runtime.GOOS != "windows" && info.Mode().Perm() != 0o700 {
		t.Errorf("cache in %s: %v, %v", local.CacheDir, info, err)
	}
	// Where that isn't possible, it lasts as long as the engine.
	blocked := local.Settings
	blocked.CacheDir = filepath.Join(local.Python, "cache") // below a file
	other, err := engine.NewLocal(blocked)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(other.CacheDir, other.WorkDir) {
		t.Errorf("cache in %s", other.CacheDir)
	}
	other.Close()
	if entries, _ := os.ReadDir(other.WorkDir); len(entries) != 1 {
		t.Errorf("left %v behind", entries)
	}
}

func TestCancel(t *testing.T) {
	for name, backend := range backends(t, enginetest.Hangs) {
		ctx, cancel := context.WithCancel(t.Context())
		start := time.Now()
		_, err := backend.Separate(ctx, request(t, enginetest.Song(t, "wav")), func(p engine.Progress) {
			if p.Stage == engine.StageSeparating {
				cancel()
			}
		})
		cancel()
		if !errors.Is(err, context.Canceled) || time.Since(start) > 15*time.Second {
			t.Errorf("%s: got %v after %v", name, err, time.Since(start))
		}
	}
}

// A PC that restarts in the middle of a song knows nothing about it afterwards.
func TestEngineRestarts(t *testing.T) {
	before, _ := serve(t, enginetest.New(t, enginetest.Hangs), engine.ServerLimits{})
	after, _ := serve(t, enginetest.New(t, enginetest.Works), engine.ServerLimits{})
	const down = "down"
	var answers atomic.Value
	answers.Store(before.URL)
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		to := answers.Load().(string)
		if to == down {
			answers.Store(after.URL)
			http.Error(w, "Bad Gateway", http.StatusBadGateway)
			return
		}
		target, _ := url.Parse(to)
		httputil.NewSingleHostReverseProxy(target).ServeHTTP(w, r)
	}))
	defer front.Close()
	remote, err := engine.NewRemote(front.URL, token, false)
	if err != nil {
		t.Fatal(err)
	}
	song := request(t, enginetest.Song(t, "wav"))
	_, err = remote.Separate(t.Context(), song, func(p engine.Progress) {
		if p.Stage == engine.StageSeparating {
			answers.CompareAndSwap(before.URL, down)
		}
	})
	if code := engine.Code(err); code != engine.CodeInterrupted || !engine.Passing(code) {
		t.Errorf("got %v", err)
	}
	if _, err := remote.Separate(t.Context(), song, func(engine.Progress) {}); err != nil {
		t.Errorf("second try: %v", err)
	}
}

func TestServerNeedsToken(t *testing.T) {
	web, _ := serve(t, enginetest.New(t, enginetest.Works), engine.ServerLimits{})
	for _, header := range []string{"", "Bearer ", "Bearer wrong", token, "Basic " + token} {
		for _, target := range []string{"GET /v1/health", "POST /v1/jobs?model=6stem&formats=flac", "GET /v1/jobs/x", "GET /other"} {
			method, path, _ := strings.Cut(target, " ")
			req, _ := http.NewRequest(method, web.URL+path, nil)
			req.Header.Set("Authorization", header)
			response, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			response.Body.Close()
			if response.StatusCode != http.StatusUnauthorized {
				t.Errorf("%s with %q: got %d", target, header, response.StatusCode)
			}
		}
	}
	if _, err := engine.NewServer(nil, "short", t.TempDir(), engine.ServerLimits{}); err == nil {
		t.Error("short token accepted")
	}
	// Container health checks have no token, and learn only that it is up.
	response, err := http.Get(web.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if body, _ := io.ReadAll(response.Body); response.StatusCode != http.StatusNoContent || len(body) != 0 {
		t.Errorf("health check: got %d %q", response.StatusCode, body)
	}
}

func post(t *testing.T, url, body string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest("POST", url, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	return response
}

func TestServerLimitsAndCleanup(t *testing.T) {
	song, _ := os.ReadFile(enginetest.Song(t, "wav"))
	web, dir := serve(t, enginetest.New(t, enginetest.Hangs), engine.ServerLimits{MaxUpload: 1 << 20, MaxJobs: 2, Abandoned: 400 * time.Millisecond})
	url := web.URL + "/v1/jobs?model=6stem&formats=flac"

	if got := post(t, url, strings.Repeat("x", 2<<20)).StatusCode; got != http.StatusRequestEntityTooLarge {
		t.Errorf("large upload: got %d", got)
	}
	for _, query := range []string{"model=../x&formats=flac", "model=6stem&formats=exe", "model=6stem"} {
		if got := post(t, web.URL+"/v1/jobs?"+query, "x").StatusCode; got != http.StatusBadRequest {
			t.Errorf("%s: got %d", query, got)
		}
	}
	var codes []int
	for range 3 {
		codes = append(codes, post(t, url, string(song)).StatusCode)
	}
	if codes[0] != 201 || codes[1] != 201 || codes[2] != 429 {
		t.Errorf("got %v, want the third refused", codes)
	}
	// Nobody asks about those jobs again, so everything should disappear.
	deadline := time.Now().Add(15 * time.Second)
	for {
		left, _ := filepath.Glob(filepath.Join(dir, "*", "*"))
		if len(left) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("files left behind: %v", left)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// Clients of an engine choose neither names nor numbers of files.
func TestServerRefusesOddUpdates(t *testing.T) {
	song, _ := os.ReadFile(enginetest.Song(t, "flac"))
	web, dir := serve(t, enginetest.New(t, enginetest.Works), engine.ServerLimits{})
	send := func(size int, names ...string) int {
		t.Helper()
		var body strings.Builder
		form := multipart.NewWriter(&body)
		for _, name := range names {
			part, _ := form.CreateFormFile(name, "x.flac")
			part.Write(song)
			io.CopyN(part, zeros{}, int64(size))
		}
		form.Close()
		req, _ := http.NewRequest("POST", web.URL+"/v1/updates?model=4stem&formats=flac", strings.NewReader(body.String()))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", form.FormDataContentType())
		response, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		return response.StatusCode
	}
	for name, names := range map[string][]string{
		"none": {}, "missing": {"drums", "bass", "other"}, "twice": {"drums", "drums", "bass", "other", "vocals"},
		"path": {"drums", "bass", "other", "../vocals"}, "more": {"drums", "bass", "other", "vocals", "guitar"},
	} {
		if got := send(0, names...); got != http.StatusBadRequest {
			t.Errorf("%s: got %d", name, got)
		}
	}
	if got := send(30<<20, "drums", "bass", "other", "vocals"); got != http.StatusRequestEntityTooLarge {
		t.Errorf("large: got %d", got)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "*", "*")); len(left) != 0 {
		t.Errorf("files left behind: %v", left)
	}
	if got := send(0, "drums", "bass", "other", "vocals"); got != http.StatusCreated {
		t.Errorf("complete: got %d", got)
	}
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

func TestRemoteDoesNotFollowRedirects(t *testing.T) {
	leaked := false
	thief := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { leaked = true }))
	defer thief.Close()
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		http.Redirect(w, r, thief.URL, http.StatusTemporaryRedirect)
	}))
	defer front.Close()
	remote, _ := engine.NewRemote(front.URL, token, false)
	if err := remote.Check(t.Context()); err == nil || leaked {
		t.Errorf("err=%v leaked=%v", err, leaked)
	}
}
