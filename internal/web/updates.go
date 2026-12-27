package web

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/pcmerc/extractor-tractor/internal/catalog"
	"github.com/pcmerc/extractor-tractor/internal/engine"
	"github.com/pcmerc/extractor-tractor/internal/httpx"
	"github.com/pcmerc/extractor-tractor/internal/store"
)

// Newer versions find out more about a song. Those that are here already can get that
// too, from the tracks that are kept, without being uploaded again. What the user made
// of a song stays: the corrected chords, sections, settings, setlists and the link.

func outdated(job store.Job) bool {
	return job.State == store.Done && job.Result.Analysis < engine.Analysis
}

type updateView struct {
	State    string  `json:"state"`
	Stage    string  `json:"stage,omitempty"`
	Fraction float64 `json:"fraction,omitempty"`
	Error    string  `json:"error,omitempty"`
}

func (s *Server) updateView(job store.Job) *updateView {
	switch job.Update.State {
	case "":
		return nil
	case store.Failed:
		return &updateView{State: store.Failed, Error: engine.Message(job.Update.Error)}
	}
	p := s.progressOf(job.ID, updating)
	return &updateView{State: job.Update.State, Stage: p.Stage, Fraction: p.Fraction}
}

// queueUpdate puts a song in the queue for updates.
func (s *Server) queueUpdate(ctx context.Context, job store.Job) error {
	return s.store.StartUpdate(ctx, job.UserID, job.ID, max(s.config.Quota.Stored, 1))
}

// enoughDisk makes sure that there is room for new tracks, or answers the request.
func (s *Server) enoughDisk(w http.ResponseWriter) bool {
	free, err := freeDisk(s.dir)
	if err == nil && free >= s.config.MinFreeDisk {
		return true
	}
	slog.Error("too little free disk space", "free", free, "error", err)
	httpx.Error(w, http.StatusServiceUnavailable, "full", "The server is out of space. Try again later.")
	return false
}

// postUpdate updates one song.
func (s *Server) postUpdate(w http.ResponseWriter, r *http.Request, user store.User) {
	job, _, ok := s.done(w, r, s.ownJob)
	if !ok || !s.enoughDisk(w) {
		return
	}
	if !outdated(job) {
		httpx.Error(w, http.StatusConflict, "current", "This song is up to date.")
		return
	}
	switch err := s.queueUpdate(r.Context(), job); {
	case errors.Is(err, store.ErrTaken): // clicked twice, or on another device
	case errors.Is(err, store.ErrNotFound):
		httpx.Error(w, http.StatusNotFound, "not_found", "That song is not here. It may have expired.")
		return
	case err != nil:
		s.quotaOr(w, r, err)
		return
	default:
		slog.Info("song update", "job", job.ID, "user", user.Username)
		s.notify()
		job.Update = store.Update{State: store.Queued}
	}
	httpx.JSON(w, http.StatusAccepted, s.updateView(job))
}

// postUpdates updates all of the user's songs that need it, except for those where it
// failed.
func (s *Server) postUpdates(w http.ResponseWriter, r *http.Request, user store.User) {
	if !s.enoughDisk(w) {
		return
	}
	jobs, err := s.store.Jobs(r.Context(), user.ID)
	if err != nil {
		internal(w, r, err)
		return
	}
	queued := 0
	for _, job := range jobs {
		if !outdated(job) || job.Update.State != "" {
			continue
		}
		err := s.queueUpdate(r.Context(), job)
		if errors.Is(err, store.ErrQuota) && queued > 0 {
			break // the rest can wait until tomorrow
		}
		if err != nil && !errors.Is(err, store.ErrTaken) && !errors.Is(err, store.ErrNotFound) {
			s.quotaOr(w, r, err)
			return
		}
		queued++
	}
	if queued > 0 {
		slog.Info("song updates", "songs", queued, "user", user.Username)
		s.notify()
	}
	httpx.JSON(w, http.StatusAccepted, map[string]int{"songs": queued})
}

// processUpdate updates one song, which stays playable meanwhile.
func (s *Server) processUpdate(parent context.Context, job store.Job) {
	ctx, end := s.begin(parent, job.ID, updating)
	defer end()
	start := time.Now()
	result, err := s.update(ctx, job)
	if parent.Err() != nil {
		return // shutting down; RequeueAll picks it up at the next start
	}
	code := ""
	if err != nil {
		if code = engine.Code(err); ctx.Err() == nil {
			slog.Error("song update failed", "job", job.ID, "code", code, "error", err)
		}
	}
	if code == engine.CodeUnreachable || code == engine.CodeBusy {
		if err := s.store.RequeueUpdate(parent, job.ID); err != nil {
			slog.Error("requeue update", "job", job.ID, "error", err)
		}
		pause(parent)
		return
	}
	switch err := s.store.FinishUpdate(parent, job.ID, result, code); {
	case errors.Is(err, store.ErrNotFound):
		s.removeFiles(job.ID) // deleted while it was running
	case err != nil:
		slog.Error("record update", "job", job.ID, "error", err)
	default:
		slog.Info("song updated", "job", job.ID, "ok", code == "", "took", time.Since(start).Round(time.Second))
	}
}

func (s *Server) update(ctx context.Context, job store.Job) (engine.Result, error) {
	failed := func(err error) (engine.Result, error) {
		return engine.Result{}, &engine.Error{Code: engine.CodeFailed, Cause: err}
	}
	model, ok := catalog.Find(job.Model)
	if !ok {
		return failed(fmt.Errorf("unknown model %q", job.Model))
	}
	songDir := filepath.Join(s.dir, job.ID)
	// Fails when the song was deleted, instead of creating its folder again.
	work := filepath.Join(songDir, "update")
	if err := errors.Join(os.RemoveAll(work), os.Mkdir(work, 0o700)); err != nil {
		return failed(err)
	}
	defer os.RemoveAll(work)
	tracks := map[string]string{}
	for _, stem := range model.Stems {
		tracks[stem] = filepath.Join(songDir, stem+"."+stemFormats[0].Ext)
	}
	result, err := s.engine.Update(ctx, engine.UpdateRequest{
		Tracks: tracks, OutDir: work, Model: model, Formats: stemFormats,
		// The operator may accept only shorter songs by now.
		MaxDuration: max(s.config.MaxDuration, time.Duration(job.Result.Seconds*float64(time.Second))),
	}, func(p engine.Progress) { s.report(job.ID, updating, p) })
	if err != nil {
		return engine.Result{}, err
	}
	if result.Analysis <= job.Result.Analysis {
		return engine.Result{}, &engine.Error{Code: engine.CodeOutdated, Cause: fmt.Errorf("the engine has version %d", result.Analysis)}
	}
	for _, part := range result.Parts {
		for _, format := range stemFormats {
			name := part.Name + "." + format.Ext
			if err := os.Rename(filepath.Join(work, name), filepath.Join(songDir, name)); err != nil {
				return failed(err)
			}
		}
	}
	// These were measured against the recording itself.
	result.Stems, result.Seconds = job.Result.Stems, job.Result.Seconds
	return result, nil
}
