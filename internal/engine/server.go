package engine

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pcmerc/extractor-tractor/internal/catalog"
	"github.com/pcmerc/extractor-tractor/internal/httpx"
	"github.com/pcmerc/extractor-tractor/internal/media"
)

// Server offers a Backend to remote clients over HTTP.
//
//	POST   /v1/jobs?model=ID&formats=flac,mp3   the audio file as the body; "plain" only converts it
//	POST   /v1/updates?model=ID&formats=...     the stems of an older song, as a multipart body with one part each
//	GET    /v1/jobs/{id}                        state, progress and result
//	GET    /v1/jobs/{id}/files/{stem}.{ext}     one finished file
//	DELETE /v1/jobs/{id}                        cancel, or clean up when done
//	GET    /v1/health                           readiness
//	GET    /healthz                             whether the server is up
//
// Everything but /healthz needs the shared token. Jobs belong to whoever knows their
// random ID, and disappear when their client stops asking about them.
type Server struct {
	backend Backend
	limits  ServerLimits
	token   [sha256.Size]byte
	dir     string
	stop    context.CancelFunc

	mu   sync.Mutex
	jobs map[string]*serverJob
}

// ServerLimits bound what clients can ask for.
type ServerLimits struct {
	MaxUpload   int64
	MaxDuration time.Duration
	MaxJobs     int           // waiting, running and not yet collected
	Abandoned   time.Duration // forget a job this long after its client's last request
}

type serverJob struct {
	dir      string
	model    catalog.Model
	formats  []media.Format
	cancel   context.CancelFunc
	finished chan struct{}

	// Guarded by Server.mu.
	status   Status
	lastSeen time.Time
	inUse    int
}

// Status is what the engine reports about a job.
type Status struct {
	State    string   `json:"state"` // running, done or failed
	Progress Progress `json:"progress"`
	Result   *Result  `json:"result,omitempty"`
	Error    string   `json:"error,omitempty"`
}

// NewServer wraps backend. Files are kept in a new directory under workDir.
func NewServer(backend Backend, token, workDir string, limits ServerLimits) (*Server, error) {
	if len(token) < 32 {
		return nil, errors.New("the engine token must have at least 32 characters")
	}
	dir, err := os.MkdirTemp(workDir, "extractor-server-")
	if err != nil {
		return nil, err
	}
	if dir, err = filepath.Abs(dir); err != nil {
		return nil, err
	}
	ctx, stop := context.WithCancel(context.Background())
	s := &Server{
		backend: backend, limits: limits, token: sha256.Sum256([]byte(token)),
		dir: dir, stop: stop, jobs: map[string]*serverJob{},
	}
	go s.reap(ctx)
	return s, nil
}

// Close cancels every job and removes all files.
func (s *Server) Close() error {
	s.stop()
	s.mu.Lock()
	jobs := s.jobs
	s.jobs = map[string]*serverJob{}
	s.mu.Unlock()
	for _, job := range jobs {
		job.cancel()
		<-job.finished
	}
	return os.RemoveAll(s.dir)
}

// Handler returns the HTTP interface.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/health", s.health)
	mux.HandleFunc("POST /v1/jobs", s.create)
	mux.HandleFunc("POST /v1/updates", s.createUpdate)
	mux.HandleFunc("GET /v1/jobs/{id}", s.status)
	mux.HandleFunc("GET /v1/jobs/{id}/files/{file}", s.file)
	mux.HandleFunc("DELETE /v1/jobs/{id}", s.remove)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		given, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		hash := sha256.Sum256([]byte(given))
		if !ok || subtle.ConstantTimeCompare(hash[:], s.token[:]) != 1 {
			slog.Warn("engine: request without a valid token", "remote", r.RemoteAddr)
			w.Header().Set("WWW-Authenticate", "Bearer")
			httpx.Error(w, http.StatusUnauthorized, "unauthorized", "A valid engine token is required.")
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		mux.ServeHTTP(w, r)
	})
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	if err := s.backend.Check(r.Context()); err != nil {
		slog.Error("engine: not ready", "error", err)
		httpx.Error(w, http.StatusServiceUnavailable, Code(err), Message(Code(err)))
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]bool{"ready": true})
}

func (s *Server) create(w http.ResponseWriter, r *http.Request) {
	s.start(w, r, func(job *serverJob) error {
		file, err := os.OpenFile(filepath.Join(job.dir, "input"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		_, err = io.Copy(file, httpx.Body(w, r, s.limits.MaxUpload))
		return errors.Join(err, file.Close())
	}, func(ctx context.Context, job *serverJob, progress func(Progress)) (Result, error) {
		input := filepath.Join(job.dir, "input")
		defer os.Remove(input)
		return s.backend.Separate(ctx, Request{
			Input: input, OutDir: filepath.Join(job.dir, "stems"), Model: job.model, Formats: job.formats, MaxDuration: s.limits.MaxDuration,
		}, progress)
	})
}

// start answers a request for a new job. First receive stores what the client sends
// in the job's folder, then run does the work while the client asks how it is going.
func (s *Server) start(w http.ResponseWriter, r *http.Request, receive func(*serverJob) error, run func(context.Context, *serverJob, func(Progress)) (Result, error)) {
	query := r.URL.Query()
	model, ok := findModel(query.Get("model"))
	if !ok {
		httpx.Error(w, http.StatusBadRequest, "bad_request", "Unknown model.")
		return
	}
	var formats []media.Format
	for name := range strings.SplitSeq(query.Get("formats"), ",") {
		format, ok := media.FindFormat(name)
		if !ok || len(formats) > 3 {
			httpx.Error(w, http.StatusBadRequest, "bad_request", "Unknown format.")
			return
		}
		formats = append(formats, format)
	}

	id := rand.Text()
	ctx, cancel := context.WithCancel(context.Background())
	job := &serverJob{
		dir: filepath.Join(s.dir, id), model: model, formats: formats,
		cancel: cancel, finished: make(chan struct{}),
		status: Status{State: "running", Progress: Progress{Stage: StageDecoding}},
		inUse:  1, // until the upload is complete
	}
	// Taking the place before reading the body keeps parallel uploads within
	// the limit too.
	s.mu.Lock()
	full := len(s.jobs) >= s.limits.MaxJobs
	if !full {
		s.jobs[id] = job
	}
	s.mu.Unlock()
	if full {
		cancel()
		httpx.Error(w, http.StatusTooManyRequests, CodeBusy, Message(CodeBusy))
		return
	}

	err := os.MkdirAll(filepath.Join(job.dir, "stems"), 0o700)
	if err == nil {
		err = receive(job)
	}
	if err != nil {
		close(job.finished)
		s.drop(id)
		if errors.Is(err, httpx.ErrTooLarge) {
			httpx.Error(w, http.StatusRequestEntityTooLarge, CodeTooLong, "That file is too large.")
			return
		}
		slog.Warn("engine: upload failed", "error", err)
		httpx.Error(w, http.StatusBadRequest, "bad_request", "The upload did not complete.")
		return
	}
	s.release(job)

	go func() {
		defer close(job.finished)
		result, err := run(ctx, job, func(p Progress) {
			s.mu.Lock()
			job.status.Progress = p
			s.mu.Unlock()
		})
		s.mu.Lock()
		defer s.mu.Unlock()
		if err != nil {
			job.status = Status{State: "failed", Error: Code(err)}
			if ctx.Err() == nil {
				slog.Error("engine: separation failed", "error", err)
			}
			return
		}
		job.status = Status{State: "done", Progress: Progress{Stage: StageEncoding, Fraction: 1}, Result: &result}
	}()
	httpx.JSON(w, http.StatusCreated, map[string]string{"id": id})
}

// use finds a job and keeps it from being reaped until release is called.
func (s *Server) use(id string) (*serverJob, Status, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	job, ok := s.jobs[id]
	if !ok {
		return nil, Status{}, false
	}
	job.inUse++
	return job, job.status, true
}

func (s *Server) release(job *serverJob) {
	s.mu.Lock()
	defer s.mu.Unlock()
	job.inUse--
	job.lastSeen = time.Now()
}

func notFound(w http.ResponseWriter) {
	httpx.Error(w, http.StatusNotFound, "not_found", "No such job.")
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	job, status, ok := s.use(r.PathValue("id"))
	if !ok {
		notFound(w)
		return
	}
	defer s.release(job)
	httpx.JSON(w, http.StatusOK, status)
}

func (s *Server) file(w http.ResponseWriter, r *http.Request) {
	job, status, ok := s.use(r.PathValue("id"))
	if !ok {
		notFound(w)
		return
	}
	defer s.release(job)
	stem, ext, _ := strings.Cut(r.PathValue("file"), ".")
	// The path is built from our own lists, never from the request.
	for _, format := range job.formats {
		if status.State == "done" && format.Ext == ext && slices.Contains(status.Result.tracks(job.model), stem) {
			file, err := os.Open(filepath.Join(job.dir, "stems", stem+"."+format.Ext))
			if err != nil {
				break
			}
			defer file.Close()
			w.Header().Set("Content-Type", format.ContentType)
			http.ServeContent(httpx.Writer(w), r, "", time.Time{}, file)
			return
		}
	}
	notFound(w)
}

func (s *Server) remove(w http.ResponseWriter, r *http.Request) {
	s.drop(r.PathValue("id"))
	w.WriteHeader(http.StatusNoContent)
}

// drop forgets a job, stops its work and deletes its files.
func (s *Server) drop(id string) {
	s.mu.Lock()
	job, ok := s.jobs[id]
	delete(s.jobs, id)
	s.mu.Unlock()
	if !ok {
		return
	}
	job.cancel()
	<-job.finished
	if err := os.RemoveAll(job.dir); err != nil {
		slog.Error("engine: remove job files", "error", err)
	}
}

// reap drops jobs whose clients have gone away.
func (s *Server) reap(ctx context.Context) {
	ticker := time.NewTicker(max(s.limits.Abandoned/4, 10*time.Millisecond))
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		var stale []string
		s.mu.Lock()
		for id, job := range s.jobs {
			if job.inUse == 0 && time.Since(job.lastSeen) > s.limits.Abandoned {
				stale = append(stale, id)
			}
		}
		s.mu.Unlock()
		for _, id := range stale {
			slog.Info("engine: dropping abandoned job")
			s.drop(id)
		}
	}
}
