package web

import (
	"crypto/rand"
	"errors"
	"net/http"

	"github.com/pcmerc/extractor-tractor/internal/httpx"
	"github.com/pcmerc/extractor-tractor/internal/store"
)

const (
	maxTitle       = 120 // characters
	maxSetlistName = 60
	maxSetlists    = 50  // per user
	maxInSetlist   = 500 // songs
)

// patchJob gives a song another title.
func (s *Server) patchJob(w http.ResponseWriter, r *http.Request, user store.User) {
	var body struct {
		Title string `json:"title"`
	}
	if err := httpx.ReadJSON(w, r, &body); err != nil {
		badRequest(w, "That request could not be read.")
		return
	}
	title := cleanText(body.Title, maxTitle)
	if title == "" {
		badRequest(w, "Give the song a title.")
		return
	}
	if err := s.store.RenameJob(r.Context(), user.ID, r.PathValue("id"), title); err != nil && !errors.Is(err, store.ErrNotFound) {
		internal(w, r, err)
		return
	}
	s.answerWithJob(w, r, user)
}

func (s *Server) getSetlists(w http.ResponseWriter, r *http.Request, user store.User) {
	lists, err := s.store.Setlists(r.Context(), user.ID)
	if err != nil {
		internal(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, lists)
}

type setlistChange struct {
	Name    string   `json:"name"`
	Songs   []string `json:"songs"`
	Version int64    `json:"version"`
}

func readSetlist(w http.ResponseWriter, r *http.Request) (setlistChange, bool) {
	var body setlistChange
	if err := httpx.ReadJSON(w, r, &body); err != nil || len(body.Songs) > maxInSetlist {
		badRequest(w, "That request could not be read.")
		return body, false
	}
	if body.Name = cleanText(body.Name, maxSetlistName); body.Name == "" {
		badRequest(w, "Give the setlist a name.")
		return body, false
	}
	return body, true
}

func (s *Server) postSetlist(w http.ResponseWriter, r *http.Request, user store.User) {
	body, ok := readSetlist(w, r)
	if !ok {
		return
	}
	list, err := s.store.CreateSetlist(r.Context(), user.ID, rand.Text(), body.Name, body.Songs, maxSetlists)
	if err != nil {
		s.quotaOr(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusCreated, list)
}

func (s *Server) putSetlist(w http.ResponseWriter, r *http.Request, user store.User) {
	body, ok := readSetlist(w, r)
	if !ok {
		return
	}
	list, err := s.store.SaveSetlist(r.Context(), user.ID, r.PathValue("id"), body.Version, body.Name, body.Songs)
	switch {
	case errors.Is(err, store.ErrChanged):
		httpx.Error(w, http.StatusConflict, "changed", "This setlist was changed on another device. Here is the latest version.")
	case errors.Is(err, store.ErrNotFound):
		httpx.Error(w, http.StatusNotFound, "not_found", "That setlist is gone.")
	case err != nil:
		internal(w, r, err)
	default:
		httpx.JSON(w, http.StatusOK, list)
	}
}

func (s *Server) deleteSetlist(w http.ResponseWriter, r *http.Request, user store.User) {
	if err := s.store.DeleteSetlist(r.Context(), user.ID, r.PathValue("id")); err != nil && !errors.Is(err, store.ErrNotFound) {
		internal(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
