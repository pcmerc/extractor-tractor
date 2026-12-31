package web

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/pcmerc/extractor-tractor/internal/catalog"
	"github.com/pcmerc/extractor-tractor/internal/coach"
	"github.com/pcmerc/extractor-tractor/internal/engine"
	"github.com/pcmerc/extractor-tractor/internal/httpx"
	"github.com/pcmerc/extractor-tractor/internal/media"
	"github.com/pcmerc/extractor-tractor/internal/music"
	"github.com/pcmerc/extractor-tractor/internal/store"
)

// Every stem is kept as FLAC, for downloads, and as MP3, which loads quickly in
// the player.
var stemFormats = func() []media.Format {
	flac, _ := media.FindFormat("flac")
	mp3, _ := media.FindFormat("mp3")
	return []media.Format{flac, mp3}
}()

type jobView struct {
	ID        string        `json:"id"`
	Title     string        `json:"title"`
	Model     string        `json:"model"`
	State     string        `json:"state"`
	Error     string        `json:"error,omitempty"`
	Stage     string        `json:"stage,omitempty"`
	Fraction  float64       `json:"fraction"`
	Ahead     int           `json:"ahead"`
	Away      bool          `json:"away,omitempty"` // waits because the engine can't be used
	Created   time.Time     `json:"created"`
	Expires   time.Time     `json:"expires,omitzero"` // not for kept songs
	Kept      bool          `json:"kept"`
	Seconds   float64       `json:"seconds"`
	BPM       float64       `json:"bpm"`
	FirstBeat float64       `json:"first_beat"`
	Stems     []engine.Stem `json:"stems"`
	Shared    bool          `json:"shared"`
	Key       *music.Key    `json:"key,omitempty"`

	// What the guitar track was split into, why it can't be split by where it
	// sounds, and how far splitting it at Music.AI is.
	Parts   []engine.Stem `json:"parts,omitempty"`
	Unsplit string        `json:"unsplit,omitempty"`
	Tuning  *int          `json:"tuning,omitempty"`
	Lead    *leadView     `json:"lead,omitempty"`

	// Whether a newer version could find out more, and how far that is. Only for the
	// owner, like the state of Lead.
	Outdated bool        `json:"outdated,omitempty"`
	Update   *updateView `json:"update,omitempty"`

	// Only when one song is asked for, because they are long.
	Beats  []float64     `json:"beats,omitempty"`
	Chords []music.Chord `json:"chords,omitempty"`
	// The sections as the engine sees them; those of the owner are in Practice.
	Suggested []music.Section `json:"suggested,omitempty"`
	Bars      *music.Bars     `json:"bars,omitempty"`
	// CorrectedBars is what the owner said about the bars, for songs behind a link.
	CorrectedBars *barSettings `json:"corrected_bars,omitempty"`
	// Whether the owner changed the key or the chords, and the number to send
	// along with the next change.
	Corrected     bool  `json:"corrected,omitempty"`
	ChordsVersion int64 `json:"chords_version,omitempty"`
	// Only for the owner.
	Practice *practice `json:"practice,omitempty"`
}

func (s *Server) view(r *http.Request, job store.Job) (jobView, error) {
	view := jobView{
		ID: job.ID, Title: job.Title, Model: job.Model, State: job.State, Created: job.CreatedAt, Kept: job.Kept,
		Seconds: job.Result.Seconds, BPM: job.Result.BPM, FirstBeat: job.Result.FirstBeat, Stems: job.Result.Stems,
		Shared: job.Shared && s.config.Sharing != SharingOff, Key: job.Key,
		Parts: parts(job), Unsplit: job.Result.Unsplit, Tuning: job.Result.Tuning, Lead: s.leadView(job),
		Outdated: outdated(job), Update: s.updateView(job),
	}
	if !job.Kept {
		view.Expires = job.ExpiresAt
	}
	switch job.State {
	case store.Failed:
		view.Error = engine.Message(job.Error)
	case store.Running:
		progress := s.progressOf(job.ID, separating)
		view.Stage, view.Fraction = progress.Stage, progress.Fraction
	case store.Queued:
		ahead, err := s.store.Ahead(r.Context(), job)
		if err != nil {
			return view, err
		}
		view.Ahead, view.Away = ahead, s.away.Load()
	}
	return view, nil
}

func (s *Server) getJobs(w http.ResponseWriter, r *http.Request, user store.User) {
	jobs, err := s.store.Jobs(r.Context(), user.ID)
	if err != nil {
		internal(w, r, err)
		return
	}
	views := make([]jobView, len(jobs))
	for i, job := range jobs {
		if views[i], err = s.view(r, job); err != nil {
			internal(w, r, err)
			return
		}
	}
	httpx.JSON(w, http.StatusOK, views)
}

// find loads the user's own job. Someone else's job looks like none at all.
func (s *Server) find(w http.ResponseWriter, r *http.Request, user store.User) (store.Job, bool) {
	job, err := s.store.Job(r.Context(), user.ID, r.PathValue("id"))
	switch {
	case errors.Is(err, store.ErrNotFound):
		httpx.Error(w, http.StatusNotFound, "not_found", "That song is not here. It may have expired.")
	case err != nil:
		internal(w, r, err)
	}
	return job, err == nil
}

// A jobSource finds the song that a request may see, or answers the request
// with an error.
type jobSource func(http.ResponseWriter, *http.Request) (store.Job, bool)

func (s *Server) ownJob(w http.ResponseWriter, r *http.Request) (store.Job, bool) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return store.Job{}, false
	}
	return s.find(w, r, user)
}

// sharedJob finds the song behind a link.
func (s *Server) sharedJob(w http.ResponseWriter, r *http.Request) (store.Job, bool) {
	if !s.links.allow(limitKey(clientIP(r, s.config.TrustedProxies))) {
		tooMany(w, "Too many requests. Wait a moment.")
		return store.Job{}, false
	}
	if s.config.Sharing != SharingAnyone {
		if _, ok := s.requireUser(w, r); !ok {
			return store.Job{}, false
		}
	}
	job, err := s.store.SharedJob(r.Context(), r.PathValue("secret"))
	switch {
	case errors.Is(err, store.ErrNotFound):
		httpx.Error(w, http.StatusNotFound, "not_found", "This link doesn't work any more. The song was deleted or is no longer shared.")
	case err != nil:
		internal(w, r, err)
	}
	return job, err == nil
}

// postShare creates a link to a song, which replaces an earlier one. Only its
// hash is stored, so it can't be shown again.
func (s *Server) postShare(w http.ResponseWriter, r *http.Request, user store.User) {
	job, _, ok := s.done(w, r, s.ownJob)
	if !ok {
		return
	}
	secret, err := s.store.Share(r.Context(), user.ID, job.ID)
	if errors.Is(err, store.ErrBarred) {
		httpx.Error(w, http.StatusForbidden, "barred", "Whoever runs this site has ended the link to this song after a report. It can't be shared again.")
		return
	}
	if err != nil {
		internal(w, r, err)
		return
	}
	slog.Info("song shared", "job", job.ID, "user", user.Username)
	// Browsers don't send the part after #, so opening the link doesn't put the
	// secret in anyone's logs. The requests that the page then makes do carry it.
	httpx.JSON(w, http.StatusCreated, map[string]string{"link": s.origin() + "/#/shared/" + secret})
}

func (s *Server) deleteShare(w http.ResponseWriter, r *http.Request, user store.User) {
	if err := s.store.Unshare(r.Context(), user.ID, r.PathValue("id")); err != nil {
		internal(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) getJob(source jobSource, own bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		job, ok := source(w, r)
		if !ok {
			return
		}
		view, err := s.view(r, job)
		if err != nil {
			internal(w, r, err)
			return
		}
		view.Beats, view.Chords, view.Corrected, view.ChordsVersion = job.Result.Beats, job.Chords, job.Corrected, job.HarmonyVersion
		view.Suggested, view.Bars = job.Result.Sections, job.Result.Bars
		// Behind a link, nobody learns how the owner practises, or whether their
		// account at another service works.
		if !own {
			view.Lead, view.Outdated, view.Update = nil, false, nil
		}
		if job.State == store.Done {
			practice, err := s.practice(r, job)
			if err != nil {
				internal(w, r, err)
				return
			}
			if own {
				view.Practice = practice
			} else if practice != nil && practice.Player != nil && practice.Player.BPM == job.Result.BPM {
				// Corrections are different: they are about the song. This one counts beats
				// of the tempo that everyone starts with.
				view.CorrectedBars = practice.Player.Bars
			}
		}
		httpx.JSON(w, http.StatusOK, view)
	}
}

func (s *Server) deleteJob(w http.ResponseWriter, r *http.Request, user store.User) {
	job, ok := s.find(w, r, user)
	if !ok {
		return
	}
	if err := s.store.DeleteJob(r.Context(), user.ID, job.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
		internal(w, r, err)
		return
	}
	s.removeFiles(job.ID)
	w.WriteHeader(http.StatusNoContent)
}

// cleanTitle turns a file name into a title that is safe to show and log. It is
// never used as a path on this server.
func cleanTitle(name string) string {
	name = strings.ToValidUTF8(name, "")
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	if ext := filepath.Ext(name); len(ext) > 1 && len(ext) <= 5 {
		name = strings.TrimSuffix(name, ext)
	}
	if name = cleanText(name, maxTitle); name == "" {
		return "Untitled"
	}
	return name
}

// cleanText turns something a user wrote into one line of at most limit
// characters, without any that can hide or reverse text.
func cleanText(text string, limit int) string {
	text = strings.Join(strings.FieldsFunc(strings.ToValidUTF8(text, ""), func(r rune) bool {
		return unicode.IsSpace(r) || unicode.In(r, unicode.Cc, unicode.Cf, unicode.Co, unicode.Zl, unicode.Zp)
	}), " ")
	if runes := []rune(text); len(runes) > limit {
		text = strings.TrimSpace(string(runes[:limit]))
	}
	return text
}

// fileName makes a title usable as a file name on the user's computer.
func fileName(title string) string {
	name := strings.Map(func(r rune) rune {
		if strings.ContainsRune(`/\:*?"<>|`, r) {
			return '_'
		}
		return r
	}, title)
	if name = strings.Trim(name, ". "); name == "" {
		return "Untitled"
	}
	return name
}

var quotaMessages = map[string]string{
	"active": "You already have songs in progress. Wait for one to finish.",
	"stored": "Your library is full. Delete a song first.",
	"kept":   "You already keep as many songs as you can. Stop keeping another one first.",
	"daily":  "You've used today's allowance. It resets at midnight UTC.",
	"queue":  "The server has too many songs waiting. Try again later.",

	"setlists": "You have as many setlists as you can. Delete another one first.",
}

func (s *Server) quotaOr(w http.ResponseWriter, r *http.Request, err error) {
	var quota *store.QuotaError
	if errors.As(err, &quota) {
		code := "quota"
		if quota.Limit == "active" || quota.Limit == "queue" {
			code = "busy" // passes by itself, so the page can wait for it
		}
		httpx.Error(w, http.StatusTooManyRequests, code, quotaMessages[quota.Limit])
		return
	}
	internal(w, r, err)
}

// postJob takes the audio file as the plain request body.
func (s *Server) postJob(w http.ResponseWriter, r *http.Request, user store.User) {
	model, ok := catalog.Find(r.URL.Query().Get("model"))
	if !ok {
		badRequest(w, "Choose one of the listed models.")
		return
	}
	tooLarge := func() {
		httpx.Error(w, http.StatusRequestEntityTooLarge, "too_large", "That file is too large.")
	}
	if r.ContentLength > s.config.MaxUpload {
		tooLarge()
		return
	}
	if !s.uploads.start(user.ID) {
		httpx.Error(w, http.StatusTooManyRequests, "busy", "Another upload of yours is still running.")
		return
	}
	defer s.uploads.done(user.ID)
	if err := s.store.CheckQuota(r.Context(), user.ID, s.config.Quota); err != nil {
		s.quotaOr(w, r, err)
		return
	}
	if !s.enoughDisk(w) {
		return
	}

	id := rand.Text()
	dir := filepath.Join(s.dir, id)
	if err := os.Mkdir(dir, 0o700); err != nil {
		internal(w, r, err)
		return
	}
	stored := false
	defer func() {
		if !stored {
			os.RemoveAll(dir)
		}
	}()
	switch err := s.receive(w, r, filepath.Join(dir, "input")); {
	case errors.Is(err, httpx.ErrTooLarge):
		tooLarge()
		return
	case errors.Is(err, media.ErrUnsupported):
		httpx.Error(w, http.StatusUnsupportedMediaType, engine.CodeUnsupported, engine.Message(engine.CodeUnsupported))
		return
	case err != nil:
		badRequest(w, "The upload did not complete. Try again.")
		return
	}
	job, err := s.store.CreateJob(r.Context(), id, user.ID, cleanTitle(r.URL.Query().Get("name")), model.ID, s.config.Quota)
	if err != nil {
		s.quotaOr(w, r, err)
		return
	}
	stored = true
	s.notify()
	slog.Info("job created", "job", id, "user", user.Username, "model", model.ID)
	view, err := s.view(r, job)
	if err != nil {
		internal(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusCreated, view)
}

func (s *Server) receive(w http.ResponseWriter, r *http.Request, path string) error {
	body := httpx.Body(w, r, s.config.MaxUpload)
	head := make([]byte, media.SniffLen)
	n, err := io.ReadFull(body, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return err
	}
	if _, err := media.Sniff(head[:n]); err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(file, io.MultiReader(bytes.NewReader(head[:n]), body))
	return errors.Join(err, file.Close())
}

func attachment(w http.ResponseWriter, name string) {
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
}

// done finds a job that has finished successfully.
func (s *Server) done(w http.ResponseWriter, r *http.Request, source jobSource) (store.Job, catalog.Model, bool) {
	job, ok := source(w, r)
	if !ok {
		return job, catalog.Model{}, false
	}
	model, ok := catalog.Find(job.Model)
	if !ok || job.State != store.Done {
		httpx.Error(w, http.StatusConflict, "not_ready", "That song is not ready yet.")
		return job, model, false
	}
	return job, model, true
}

func (s *Server) getStem(source jobSource) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		job, model, ok := s.done(w, r, source)
		if !ok {
			return
		}
		stem, ext, _ := strings.Cut(r.PathValue("file"), ".")
		for _, format := range stemFormats {
			// The path is built from our own lists, never from the request.
			if format.Ext != ext || !model.HasStem(stem) && !hasPart(job, stem) {
				continue
			}
			file, err := os.Open(filepath.Join(s.dir, job.ID, stem+"."+format.Ext))
			if err != nil {
				internal(w, r, err)
				return
			}
			defer file.Close()
			header := w.Header()
			header.Set("Content-Type", format.ContentType)
			// The browser may keep a copy but must ask, and so be signed in, each time.
			header.Set("Cache-Control", "private, no-cache")
			tag := job.ID + "-" + stem + "-" + format.Ext
			if !model.HasStem(stem) {
				tag += fmt.Sprintf("-%d", job.Result.Analysis) // updating the song may replace it
			}
			header.Set("ETag", `"`+tag+`"`)
			if r.URL.Query().Has("download") {
				attachment(w, fileName(job.Title)+" - "+stem+"."+format.Ext)
			}
			http.ServeContent(httpx.Writer(w), r, "", time.Time{}, file)
			return
		}
		httpx.Error(w, http.StatusNotFound, "not_found", "There is no such track.")
	}
}

func (s *Server) getArchive(source jobSource) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		job, model, ok := s.done(w, r, source)
		if !ok {
			return
		}
		format := stemFormats[0]
		if r.URL.Query().Get("format") == "mp3" {
			format = stemFormats[1]
		}
		name := fileName(job.Title)
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Cache-Control", "no-store")
		attachment(w, name+" - stems.zip")
		archive := zip.NewWriter(httpx.Writer(w))
		tracks := slices.Clone(model.Stems)
		for _, part := range parts(job) {
			tracks = append(tracks, part.Name)
		}
		for i, stem := range tracks {
			folder := ""
			if i >= len(model.Stems) {
				folder = "guitar parts/" // so that nobody mixes them with the whole guitar
			}
			// Stored as is: these files are compressed already.
			entry, err := archive.CreateHeader(&zip.FileHeader{Name: folder + name + " - " + stem + "." + format.Ext, Method: zip.Store, Modified: job.CreatedAt})
			if err == nil {
				err = copyFile(entry, filepath.Join(s.dir, job.ID, stem+"."+format.Ext))
			}
			if err != nil {
				// The status is already sent. Cutting the connection tells the
				// browser that the file is incomplete.
				slog.Warn("archive interrupted", "job", job.ID, "error", err)
				panic(http.ErrAbortHandler)
			}
		}
		if err := archive.Close(); err != nil {
			panic(http.ErrAbortHandler)
		}
	}
}

func copyFile(w io.Writer, path string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	_, err = io.Copy(w, file)
	return err
}

// postCoach streams an answer as one JSON object per line.
func (s *Server) postCoach(w http.ResponseWriter, r *http.Request, user store.User) {
	if s.config.Coach == nil {
		httpx.Error(w, http.StatusNotFound, "not_found", "The practice coach is not set up here.")
		return
	}
	job, _, ok := s.done(w, r, s.ownJob)
	if !ok {
		return
	}
	var body struct {
		Messages []coach.Message `json:"messages"`
		Practice coach.Practice  `json:"practice"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	if err := decoder.Decode(&body); err != nil {
		badRequest(w, "That request could not be read.")
		return
	}
	song := coach.Song{Title: job.Title, Beats: job.Result.Beats, Bars: job.Result.Bars, Seconds: job.Result.Seconds, BPM: job.Result.BPM, Key: job.Key, Chords: job.Chords, Corrected: job.Corrected, Sections: job.Result.Sections, Tuning: job.Result.Tuning}
	for _, stem := range slices.Concat(job.Result.Stems, parts(job)) {
		song.Stems = append(song.Stems, coach.Stem{Name: stem.Name, LevelDB: stem.LevelDB})
	}
	practice, err := s.practice(r, job)
	if err != nil {
		internal(w, r, err)
		return
	}
	if practice != nil && practice.Player != nil && practice.Player.Bars != nil && practice.Player.Bars.corrected() {
		song.Bars = nil // because the estimate was wrong
	}
	if err := coach.Validate(song, body.Practice, body.Messages); err != nil {
		badRequest(w, "Keep questions under 2000 characters. If the conversation is long, start a new one.")
		return
	}
	if !s.answers.start(user.ID) {
		httpx.Error(w, http.StatusTooManyRequests, "quota", "The coach is still answering your last question.")
		return
	}
	defer s.answers.done(user.ID)
	if err := s.store.Use(r.Context(), user.ID, "coach", s.config.CoachDaily); err != nil {
		var quota *store.QuotaError
		if errors.As(err, &quota) {
			httpx.Error(w, http.StatusTooManyRequests, "quota", "You've asked the coach all of today's questions. It resets at midnight UTC.")
			return
		}
		internal(w, r, err)
		return
	}

	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	out := httpx.Writer(w)
	send := func(line map[string]string) error {
		if err := json.NewEncoder(out).Encode(line); err != nil {
			return err
		}
		return http.NewResponseController(w).Flush()
	}
	err = s.config.Coach.Ask(r.Context(), song, body.Practice, body.Messages, func(text string) error {
		return send(map[string]string{"text": text})
	})
	switch {
	case err == nil:
		send(map[string]string{"end": "ok"})
	case r.Context().Err() != nil: // the user closed the page
	case errors.Is(err, coach.ErrDeclined):
		send(map[string]string{"error": "The coach can't help with that. Try asking another way."})
	default:
		slog.Error("coach failed", "error", err)
		send(map[string]string{"error": "The coach isn't available right now."})
	}
}
