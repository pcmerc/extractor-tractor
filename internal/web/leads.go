package web

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/pcmerc/extractor-tractor/internal/engine"
	"github.com/pcmerc/extractor-tractor/internal/httpx"
	"github.com/pcmerc/extractor-tractor/internal/musicai"
	"github.com/pcmerc/extractor-tractor/internal/store"
)

// Splitting the guitar track into lead and rhythm at Music.AI, which users pay
// themselves, with their own keys.
//
// This server never stores a key. The user's browser keeps it in a cookie that is
// encrypted with a secret of this server, so that neither a copy of the database
// nor one of the cookie gives it away. While a track is being split, the key is in
// this server's memory.

const (
	keyPath  = "/api/musicai" // the only addresses to which browsers send the cookie
	keepKey  = 30 * 24 * time.Hour
	leadsDay = 20 // per user, to protect the server; the user pays for them
)

// openSeal reads the secret for the cookies, or creates it.
func openSeal(path string) (cipher.AEAD, error) {
	secret, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		secret = make([]byte, 32)
		rand.Read(secret)
		err = os.WriteFile(path, secret, 0o600)
	}
	if err != nil {
		return nil, err
	}
	if len(secret) != 32 {
		return nil, fmt.Errorf("%s is damaged; delete it to get a new one", path)
	}
	block, err := aes.NewCipher(secret)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func (s *Server) keyCookie() string {
	if s.secure {
		return "__Secure-musicai" // browsers accept it over https only
	}
	return "musicai"
}

// owner ties a cookie to one account: anyone else who has it can't use it.
func owner(user store.User) []byte {
	return fmt.Appendf(nil, "Music.AI key of %d %s %d", user.ID, user.Username, user.CreatedAt.Unix())
}

type sealedKey struct {
	Key   string `json:"key"`
	Until int64  `json:"until"`
}

func (s *Server) saveKey(w http.ResponseWriter, user store.User, key string) error {
	data, err := json.Marshal(sealedKey{key, time.Now().Add(keepKey).Unix()})
	if err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{
		Name: s.keyCookie(), Value: base64.RawURLEncoding.EncodeToString(s.seal.Seal(nil, nil, data, owner(user))),
		Path: keyPath, MaxAge: int(keepKey.Seconds()), HttpOnly: true, Secure: s.secure, SameSite: http.SameSiteStrictMode,
	})
	return nil
}

// dropKey makes the browser forget the key.
func (s *Server) dropKey(w http.ResponseWriter) {
	if s.config.MusicAI != nil {
		http.SetCookie(w, &http.Cookie{Name: s.keyCookie(), Path: keyPath, MaxAge: -1, HttpOnly: true, Secure: s.secure, SameSite: http.SameSiteStrictMode})
	}
}

// savedKey returns the key that came with the request, or "".
func (s *Server) savedKey(r *http.Request, user store.User) string {
	cookie, err := r.Cookie(s.keyCookie())
	if err != nil {
		return ""
	}
	data, err := base64.RawURLEncoding.DecodeString(cookie.Value)
	if err != nil {
		return ""
	}
	var saved sealedKey
	if data, err = s.seal.Open(nil, nil, data, owner(user)); err != nil || json.Unmarshal(data, &saved) != nil || time.Now().Unix() > saved.Until {
		return ""
	}
	return saved.Key
}

type musicAIView struct {
	Key       bool               `json:"key"` // whether this browser has one
	Workflows []musicai.Workflow `json:"workflows"`
}

// getMusicAI says whether this browser has a key, and what the user set up at the
// service.
func (s *Server) getMusicAI(w http.ResponseWriter, r *http.Request, user store.User) {
	key := s.savedKey(r, user)
	if key == "" {
		httpx.JSON(w, http.StatusOK, musicAIView{})
		return
	}
	s.listWorkflows(w, r, user, key, false)
}

// putMusicAIKey takes a key, if the service accepts it.
func (s *Server) putMusicAIKey(w http.ResponseWriter, r *http.Request, user store.User) {
	var body struct {
		Key string `json:"key"`
	}
	if err := httpx.ReadJSON(w, r, &body); err != nil || !musicai.ValidKey(body.Key) {
		badRequest(w, "That doesn't look like a key.")
		return
	}
	s.listWorkflows(w, r, user, body.Key, true)
}

func (s *Server) listWorkflows(w http.ResponseWriter, r *http.Request, user store.User, key string, save bool) {
	// Or this server would be handy for trying out stolen keys.
	if !s.musicAI.allow(user.Username) {
		tooMany(w, "Too many attempts. Wait a minute and try again.")
		return
	}
	workflows, err := s.config.MusicAI.Workflows(r.Context(), key)
	if err != nil {
		slog.Warn("Music.AI: list workflows", "user", user.Username, "error", err)
		if musicai.Code(err) == musicai.CodeKey {
			s.dropKey(w)
		}
		httpx.Error(w, http.StatusBadGateway, "music_ai_"+musicai.Code(err), musicai.Message(musicai.Code(err)))
		return
	}
	if save {
		if err := s.saveKey(w, user, key); err != nil {
			internal(w, r, err)
			return
		}
		slog.Info("Music.AI key accepted", "user", user.Username)
	}
	httpx.JSON(w, http.StatusOK, musicAIView{true, workflows})
}

func (s *Server) deleteMusicAIKey(w http.ResponseWriter, r *http.Request, user store.User) {
	s.dropKey(w)
	w.WriteHeader(http.StatusNoContent)
}

type leadView struct {
	State string `json:"state"`
	Stage string `json:"stage,omitempty"`
	Error string `json:"error,omitempty"`
}

func (s *Server) leadView(job store.Job) *leadView {
	view := &leadView{State: job.Lead.State}
	switch job.Lead.State {
	case "":
		return nil
	case store.Failed:
		view.Error = musicai.Message(job.Lead.Error)
	case store.Running:
		s.mu.Lock()
		view.Stage = s.progress[job.ID].Stage
		s.mu.Unlock()
	}
	return view
}

// parts lists what there is of the guitar track besides the whole.
func parts(job store.Job) []engine.Stem {
	parts := slices.Clone(job.Result.Parts)
	if job.Lead.State == store.Done {
		parts = append(parts, engine.Stem{Name: engine.GuitarLead}, engine.Stem{Name: engine.GuitarRhythm})
	}
	return parts
}

func hasPart(job store.Job, name string) bool {
	return slices.ContainsFunc(parts(job), func(part engine.Stem) bool { return part.Name == name })
}

// leadTask is one guitar track to split. It holds the user's key and must not be
// logged.
type leadTask struct {
	job                   store.Job
	key, workflow, remote string
}

// postLead sends the guitar track of a song to the service.
func (s *Server) postLead(w http.ResponseWriter, r *http.Request, user store.User) {
	job, model, ok := s.done(w, r, s.ownJob)
	if !ok {
		return
	}
	var body struct {
		Workflow string `json:"workflow"`
	}
	if err := httpx.ReadJSON(w, r, &body); err != nil || !musicai.ValidWorkflow(body.Workflow) {
		badRequest(w, "Choose one of your workflows.")
		return
	}
	if !model.HasStem("guitar") || job.Result.Unsplit == engine.UnsplitAbsent {
		httpx.Error(w, http.StatusConflict, "no_guitar", "This song has no guitar track to split.")
		return
	}
	key := s.savedKey(r, user)
	if key == "" {
		httpx.Error(w, http.StatusConflict, "no_key", "Enter your Music.AI key first.")
		return
	}
	if free, err := freeDisk(s.dir); err != nil || free < s.config.MinFreeDisk {
		slog.Error("too little free disk space for guitar tracks", "free", free, "error", err)
		httpx.Error(w, http.StatusServiceUnavailable, "full", "The server is out of space. Try again later.")
		return
	}
	if !s.leading.start(user.ID) {
		httpx.Error(w, http.StatusTooManyRequests, "busy", "Another guitar track of yours is still being split.")
		return
	}
	started := false
	defer func() {
		if !started {
			s.leading.done(user.ID)
		}
	}()
	if err := s.store.Use(r.Context(), user.ID, "lead", leadsDay); err != nil {
		s.quotaOr(w, r, err)
		return
	}
	remote, err := s.store.StartLead(r.Context(), user.ID, job.ID)
	switch {
	case errors.Is(err, store.ErrTaken):
		httpx.Error(w, http.StatusConflict, "taken", "This guitar track is split already, or about to be.")
		return
	case errors.Is(err, store.ErrNotFound):
		httpx.Error(w, http.StatusNotFound, "not_found", "That song is not here. It may have expired.")
		return
	case err != nil:
		internal(w, r, err)
		return
	}
	select {
	case s.leads <- leadTask{job, key, body.Workflow, remote}:
		started = true
	default:
		s.finishLead(context.WithoutCancel(r.Context()), job.ID, musicai.CodeInterrupted)
		httpx.Error(w, http.StatusTooManyRequests, "busy", quotaMessages["queue"])
		return
	}
	slog.Info("guitar track goes to Music.AI", "job", job.ID, "user", user.Username, "again", remote != "")
	job.Lead = store.Lead{State: store.Running}
	httpx.JSON(w, http.StatusAccepted, s.leadView(job))
}

func (s *Server) leadWork(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case task := <-s.leads:
			s.splitLead(ctx, task)
			s.leading.done(task.job.UserID)
		}
	}
}

func (s *Server) splitLead(parent context.Context, task leadTask) {
	id := task.job.ID
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	s.mu.Lock()
	s.running[id] = cancel // for when the song is deleted
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.running, id)
		delete(s.progress, id)
		s.mu.Unlock()
	}()
	// It may have been deleted before that.
	if _, err := s.store.Job(ctx, task.job.UserID, id); err != nil {
		return
	}

	start, remote := time.Now(), task.remote
	err := s.lead(ctx, task, &remote)
	if parent.Err() != nil {
		return // shutting down; InterruptLeads explains it to the user
	}
	code := ""
	if err != nil {
		code = musicai.Code(err)
		if ctx.Err() == nil {
			slog.Error("splitting a guitar track failed", "job", id, "code", code, "error", err)
		}
	}
	gone := s.finishLead(parent, id, code)
	if gone {
		s.removeFiles(id) // deleted meanwhile
	}
	slog.Info("guitar track is done", "job", id, "ok", code == "", "took", time.Since(start).Round(time.Second))
	// After a failure it is still needed: the next attempt goes on from there.
	if remote != "" && (code == "" || gone) {
		if err := s.config.MusicAI.Delete(context.WithoutCancel(parent), task.key, remote); err != nil {
			slog.Warn("Music.AI: the finished job couldn't be deleted there", "job", id, "error", err)
		}
	}
}

// finishLead records the outcome, and returns whether the song is gone.
func (s *Server) finishLead(ctx context.Context, id, code string) bool {
	err := s.store.FinishLead(ctx, id, code)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		slog.Error("record a guitar track", "job", id, "error", err)
	}
	return errors.Is(err, store.ErrNotFound)
}

// lead has the track split and puts the two parts beside the stems. It keeps
// *remote up to date.
func (s *Server) lead(ctx context.Context, task leadTask, remote *string) error {
	songDir := filepath.Join(s.dir, task.job.ID)
	work := filepath.Join(songDir, "lead")
	if err := errors.Join(os.RemoveAll(work), os.Mkdir(work, 0o700)); err != nil {
		return err
	}
	defer os.RemoveAll(work)
	setRemote := func(id string) error {
		*remote = id
		return s.store.SetLeadRemote(ctx, task.job.ID, id)
	}
	names := []string{engine.GuitarLead, engine.GuitarRhythm}
	answer := func(name string) string { return filepath.Join(work, name+".answer") }
	if err := s.config.MusicAI.Split(ctx, task.key, musicai.Job{
		Workflow: task.workflow, Input: filepath.Join(songDir, "guitar."+stemFormats[0].Ext), Type: stemFormats[0].ContentType, Lead: answer(names[0]), Rhythm: answer(names[1]),
		MaxFile: max(s.config.MaxUpload, 500<<20), ID: *remote, Started: setRemote,
		Stage: func(stage string) {
			s.mu.Lock()
			s.progress[task.job.ID] = engine.Progress{Stage: stage}
			s.mu.Unlock()
		},
	}); err != nil {
		return err
	}
	for _, name := range names {
		if err := s.convert(ctx, answer(name), filepath.Join(work, name), task.job.Result.Seconds); err != nil {
			if musicai.Code(err) == musicai.CodeAudio {
				err = errors.Join(err, setRemote("")) // another workflow may do better
			}
			return err
		}
	}
	for _, name := range names {
		for _, format := range stemFormats {
			if err := os.Rename(filepath.Join(work, name, engine.Plain.Stems[0]+"."+format.Ext), filepath.Join(songDir, name+"."+format.Ext)); err != nil {
				return err
			}
		}
	}
	return nil
}

// convert has the engine open a file that came from the service, and write it in
// our formats into dir. An engine that is away or full gets some time.
func (s *Server) convert(ctx context.Context, path, dir string, seconds float64) error {
	if err := os.Mkdir(dir, 0o700); err != nil {
		return err
	}
	for start := time.Now(); ; {
		result, err := s.engine.Separate(ctx, engine.Request{Input: path, OutDir: dir, Model: engine.Plain, Formats: stemFormats, MaxDuration: s.config.MaxDuration}, func(engine.Progress) {})
		switch code := engine.Code(err); {
		case err == nil && math.Abs(result.Seconds-seconds) > 1:
			return &musicai.Error{Code: musicai.CodeAudio, Cause: fmt.Errorf("%.1f seconds instead of %.1f", result.Seconds, seconds)}
		case err == nil:
			return nil
		case ctx.Err() != nil:
			return ctx.Err()
		case code == engine.CodeUnsupported || code == engine.CodeNoAudio || code == engine.CodeTooLong || code == engine.CodeTooShort:
			return &musicai.Error{Code: musicai.CodeAudio, Cause: err}
		case code != engine.CodeBusy && code != engine.CodeUnreachable || time.Since(start) > 10*time.Minute:
			return &musicai.Error{Code: musicai.CodeEngine, Cause: err}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
}
