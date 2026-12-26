package web

import (
	"errors"
	"net/http"

	"github.com/pcmerc/extractor-tractor/internal/httpx"
	"github.com/pcmerc/extractor-tractor/internal/music"
	"github.com/pcmerc/extractor-tractor/internal/store"
)

const maxChords = 5000 // in one song

// harmony is the answer to a change of the key or the chords.
type harmony struct {
	Version int64 `json:"version"`
	*store.Harmony
}

func validHarmony(h store.Harmony, seconds float64) bool {
	if h.Key == nil || !h.Key.Valid() || len(h.Chords) == 0 || len(h.Chords) > maxChords {
		return false
	}
	last := -1.0
	for _, chord := range h.Chords {
		if !chord.Valid() || !between(chord.Start, 0, seconds+0.1) || chord.Start <= last {
			return false
		}
		last = chord.Start
	}
	return true
}

// putChords stores the key and all chords as the owner corrected them. Like the
// practice settings, only values that were understood and checked are stored.
func (s *Server) putChords(w http.ResponseWriter, r *http.Request, user store.User) {
	job, _, ok := s.done(w, r, s.ownJob)
	if !ok {
		return
	}
	var body struct {
		Version int64         `json:"version"`
		Key     *music.Key    `json:"key"`
		Chords  []music.Chord `json:"chords"`
	}
	if err := httpx.ReadLongJSON(w, r, &body, maxChords*100); err != nil {
		badRequest(w, "That request could not be read.")
		return
	}
	corrected := store.Harmony{Key: body.Key, Chords: body.Chords}
	if !validHarmony(corrected, job.Result.Seconds) {
		badRequest(w, "Those chords can't be saved.")
		return
	}
	if version, ok := s.saveHarmony(w, r, job, body.Version, &corrected); ok {
		httpx.JSON(w, http.StatusOK, harmony{Version: version})
	}
}

// deleteChords goes back to what the engine found.
func (s *Server) deleteChords(w http.ResponseWriter, r *http.Request, user store.User) {
	job, _, ok := s.done(w, r, s.ownJob)
	if !ok {
		return
	}
	if version, ok := s.saveHarmony(w, r, job, job.HarmonyVersion, nil); ok {
		httpx.JSON(w, http.StatusOK, harmony{version, &store.Harmony{Key: job.Result.Key, Chords: job.Result.Chords}})
	}
}

func (s *Server) saveHarmony(w http.ResponseWriter, r *http.Request, job store.Job, version int64, corrected *store.Harmony) (int64, bool) {
	version, err := s.store.SaveHarmony(r.Context(), job.UserID, job.ID, version, corrected)
	switch {
	case errors.Is(err, store.ErrChanged):
		httpx.Error(w, http.StatusConflict, "changed", "The chords were changed on another device.")
	case errors.Is(err, store.ErrNotFound):
		httpx.Error(w, http.StatusNotFound, "not_found", "That song is not here. It may have expired.")
	case err != nil:
		internal(w, r, err)
	}
	return version, err == nil
}
