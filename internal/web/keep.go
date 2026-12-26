package web

import (
	"errors"
	"net/http"

	"github.com/pcmerc/extractor-tractor/internal/httpx"
	"github.com/pcmerc/extractor-tractor/internal/store"
)

// putKeep exempts a song from being deleted when its time is up.
func (s *Server) putKeep(w http.ResponseWriter, r *http.Request, user store.User) {
	job, _, ok := s.done(w, r, s.ownJob)
	if !ok {
		return
	}
	if err := s.store.Keep(r.Context(), user.ID, job.ID, s.config.Quota.Kept); err != nil && !errors.Is(err, store.ErrNotFound) {
		s.quotaOr(w, r, err)
		return
	}
	s.answerWithJob(w, r, user)
}

// deleteKeep gives a song the usual time again, starting now.
func (s *Server) deleteKeep(w http.ResponseWriter, r *http.Request, user store.User) {
	job, ok := s.find(w, r, user)
	if !ok {
		return
	}
	if err := s.store.StopKeeping(r.Context(), user.ID, job.ID, s.config.Quota.KeepFor); err != nil {
		internal(w, r, err)
		return
	}
	s.answerWithJob(w, r, user)
}

// answerWithJob sends the song as it is after a change.
func (s *Server) answerWithJob(w http.ResponseWriter, r *http.Request, user store.User) {
	job, ok := s.find(w, r, user)
	if !ok {
		return
	}
	view, err := s.view(r, job)
	if err != nil {
		internal(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, view)
}
