// Package web is the browser application: accounts, uploads, jobs and the
// practice player. It never looks inside an audio file; that is left to the
// engine, which can run in a separate container or on another machine.
package web

import (
	"cmp"
	"context"
	"crypto/cipher"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pcmerc/extractor-tractor/internal/auth"
	"github.com/pcmerc/extractor-tractor/internal/catalog"
	"github.com/pcmerc/extractor-tractor/internal/coach"
	"github.com/pcmerc/extractor-tractor/internal/engine"
	"github.com/pcmerc/extractor-tractor/internal/httpx"
	"github.com/pcmerc/extractor-tractor/internal/musicai"
	"github.com/pcmerc/extractor-tractor/internal/store"
)

//go:embed static
var static embed.FS

// Registration modes.
const (
	RegistrationInvite = "invite" // new accounts need an invite code
	RegistrationOpen   = "open"   // anyone can create an account
	RegistrationClosed = "closed" // accounts are created on the command line
)

// Sharing modes: who can open a link to someone else's song.
const (
	SharingAccounts = "accounts" // people who are signed in
	SharingAnyone   = "anyone"
	SharingOff      = "off"
)

// Config holds what the operator can choose.
type Config struct {
	PublicURL      string // the address users type, such as https://stems.example.com
	DataDir        string
	Registration   string
	Sharing        string
	TrustedProxies []netip.Prefix
	MaxUpload      int64
	MaxDuration    time.Duration
	Quota          store.Quota
	Parallel       int   // songs sent to the engine at once
	MinFreeDisk    int64 // refuse uploads below this
	Coach          *coach.Coach
	CoachDaily     int             // questions per user and day
	MusicAI        *musicai.Client // nil if users can't use it
	Mail           Mailer          // nil if this server can't send any
	retry          time.Duration   // how long to leave an engine alone that isn't ready; for tests
}

// Server is the web application.
type Server struct {
	config  Config
	store   *store.Store
	engine  engine.Backend
	host    string
	secure  bool
	dir     string // job files, one directory per job
	handler http.Handler

	patterns []string // all routes, so that a test can check that none is open by mistake

	perIP, signIn, signInUser, register, links, musicAI *limiter
	resets, addresses, codes, mistakes, warnings, files *limiter
	reports, reportMails                                *limiter
	uploads, answers, leading                           oneAtATime
	wake                                                chan struct{}
	leads                                               chan leadTask
	letters                                             chan func(context.Context) // each sends a message
	seal                                                cipher.AEAD                // for cookies; nil without Music.AI
	secrets                                             cipher.AEAD                // for what is in the database
	site                                                *auth.Site                 // for passkeys; nil if they can't be used

	away atomic.Bool // the engine can't be used right now, so songs wait

	mu       sync.Mutex
	running  map[activity]context.CancelFunc
	progress map[activity]engine.Progress
}

// activity is some work on a song. Different kinds can go on at the same time.
type activity struct{ job, kind string }

const (
	separating = "separating"
	leading    = "leading" // splitting the guitar track at Music.AI
	updating   = "updating"
)

// begin notes that work on a song starts. Deleting the song stops it. The function it
// returns must be called at the end.
func (s *Server) begin(parent context.Context, id, kind string) (context.Context, func()) {
	ctx, cancel := context.WithCancel(parent)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.running[activity{id, kind}] = cancel
	return ctx, func() {
		cancel()
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.running, activity{id, kind})
		delete(s.progress, activity{id, kind})
	}
}

func (s *Server) report(id, kind string, p engine.Progress) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.progress[activity{id, kind}] = p
}

func (s *Server) progressOf(id, kind string) engine.Progress {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.progress[activity{id, kind}]
}

// New prepares the application. Run must be called to process jobs.
func New(config Config, db *store.Store, backend engine.Backend) (*Server, error) {
	public, err := url.Parse(config.PublicURL)
	if err != nil || public.Host == "" || strings.Trim(public.Path, "/") != "" {
		return nil, fmt.Errorf("public address %q must look like https://stems.example.com", config.PublicURL)
	}
	// Plain http is refused for anything but this machine, because passwords
	// and session cookies would cross the network readable.
	if _, err := httpx.CheckURL(config.PublicURL, false); err != nil {
		return nil, fmt.Errorf("public address: %w", err)
	}
	switch config.Registration {
	case RegistrationInvite, RegistrationOpen, RegistrationClosed:
	default:
		return nil, fmt.Errorf("unknown registration mode %q", config.Registration)
	}
	switch config.Sharing {
	case SharingAccounts, SharingAnyone, SharingOff:
	default:
		return nil, fmt.Errorf("unknown sharing mode %q", config.Sharing)
	}
	dir := filepath.Join(config.DataDir, "jobs")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := &Server{
		config: config, store: db, engine: backend, dir: dir,
		host: public.Host, secure: public.Scheme == "https",
		perIP:       newLimiter(120, 100*time.Millisecond),
		files:       newLimiter(1000, 20*time.Millisecond),
		signIn:      newLimiter(10, 20*time.Second),
		signInUser:  newLimiter(20, time.Minute),
		register:    newLimiter(5, 10*time.Minute),
		links:       newLimiter(100, 5*time.Second), // opening a song takes 7
		musicAI:     newLimiter(20, 10*time.Second),
		resets:      newLimiter(5, 2*time.Minute),
		addresses:   newLimiter(3, 20*time.Minute),
		codes:       newLimiter(10, time.Minute),
		mistakes:    newLimiter(3, 8*time.Hour),
		warnings:    newLimiter(1, 24*time.Hour),
		reports:     newLimiter(5, 5*time.Minute),
		reportMails: newLimiter(1, time.Hour),
		uploads:     oneAtATime{limit: 1},
		answers:     oneAtATime{limit: 1},
		leading:     oneAtATime{limit: 1},
		wake:        make(chan struct{}, 1),
		leads:       make(chan leadTask, 20),
		letters:     make(chan func(context.Context), 100),
		site:        passkeySite(public),
		running:     map[activity]context.CancelFunc{},
		progress:    map[activity]engine.Progress{},
	}
	if s.secrets, err = openSeal(filepath.Join(config.DataDir, "secrets.key")); err != nil {
		return nil, err
	}
	if config.MusicAI != nil {
		if s.seal, err = openSeal(filepath.Join(config.DataDir, "cookie.key")); err != nil {
			return nil, err
		}
	}
	assets, err := fs.Sub(static, "static")
	if err != nil {
		return nil, err
	}
	s.handler = s.routes(assets)
	return s, nil
}

func (s *Server) routes(assets fs.FS) http.Handler {
	mux := http.NewServeMux()
	handle := func(pattern string, handler http.HandlerFunc) {
		mux.HandleFunc(pattern, handler)
		s.patterns = append(s.patterns, pattern)
	}
	handle("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, assets, "index.html")
	})
	handle("GET /assets/{path...}", func(w http.ResponseWriter, r *http.Request) {
		path := "assets/" + r.PathValue("path")
		if info, err := fs.Stat(assets, path); err != nil || info.IsDir() {
			http.NotFound(w, r)
			return
		}
		http.ServeFileFS(w, r, assets, path)
	})

	handle("GET /api/session", s.getSession)
	handle("POST /api/register", s.postRegister)
	handle("POST /api/login", s.postLogin)
	handle("POST /api/login/second", s.postSecond)
	handle("POST /api/logout", s.postLogout)
	handle("POST /api/reset", s.postReset)
	handle("POST /api/reset/check", s.postResetCheck)
	handle("GET /api/account", s.signedIn(s.getAccount))
	handle("POST /api/account/codes", s.withPassword(s.postCodes))
	handle("POST /api/account/authenticator/start", s.withPassword(s.startAuthenticator))
	handle("POST /api/account/authenticator", s.signedIn(s.postAuthenticator))
	handle("POST /api/account/authenticator/delete", s.withPassword(s.deleteAuthenticator))
	handle("POST /api/account/passkeys/delete", s.signedIn(s.deletePasskey))
	if s.site != nil {
		handle("POST /api/account/passkeys/start", s.withPassword(s.startPasskey))
		handle("POST /api/account/passkeys", s.signedIn(s.postPasskey))
	}
	handle("POST /api/account/email/delete", s.withPassword(s.deleteEmail))
	if s.config.Mail != nil {
		handle("POST /api/reset/request", s.postResetRequest)
		handle("POST /api/account/email", s.signedIn(s.postEmail))
		handle("POST /api/email/check", s.postEmailCheck)
		handle("POST /api/email/confirm", s.postEmailConfirm)
	}
	handle("POST /api/account/password", s.signedIn(s.postPassword))
	handle("POST /api/account/delete", s.signedIn(s.postDeleteAccount))
	handle("GET /api/jobs", s.signedIn(s.getJobs))
	handle("POST /api/jobs", s.signedIn(s.postJob))
	handle("GET /api/jobs/{id}", s.getJob(s.ownJob, true))
	handle("PATCH /api/jobs/{id}", s.signedIn(s.patchJob))
	handle("DELETE /api/jobs/{id}", s.signedIn(s.deleteJob))
	handle("PUT /api/jobs/{id}/keep", s.signedIn(s.putKeep))
	handle("DELETE /api/jobs/{id}/keep", s.signedIn(s.deleteKeep))
	handle("PUT /api/jobs/{id}/chords", s.signedIn(s.putChords))
	handle("DELETE /api/jobs/{id}/chords", s.signedIn(s.deleteChords))
	handle("GET /api/jobs/{id}/stems/{file}", s.getStem(s.ownJob))
	handle("GET /api/jobs/{id}/archive", s.getArchive(s.ownJob))
	handle("PATCH /api/jobs/{id}/practice", s.signedIn(s.patchPractice))
	handle("POST /api/jobs/{id}/coach", s.signedIn(s.postCoach))
	handle("POST /api/jobs/{id}/update", s.signedIn(s.postUpdate))
	handle("POST /api/updates", s.signedIn(s.postUpdates))
	handle("DELETE /api/notices", s.signedIn(s.deleteNotices))
	handle("GET /api/setlists", s.signedIn(s.getSetlists))
	handle("POST /api/setlists", s.signedIn(s.postSetlist))
	handle("PUT /api/setlists/{id}", s.signedIn(s.putSetlist))
	handle("DELETE /api/setlists/{id}", s.signedIn(s.deleteSetlist))

	if s.config.MusicAI != nil {
		handle("GET /api/musicai", s.signedIn(s.getMusicAI))
		handle("PUT /api/musicai/key", s.signedIn(s.putMusicAIKey))
		handle("DELETE /api/musicai/key", s.signedIn(s.deleteMusicAIKey))
		handle("POST /api/musicai/songs/{id}", s.signedIn(s.postLead))
	}
	if s.config.Sharing != SharingOff {
		handle("POST /api/jobs/{id}/share", s.signedIn(s.postShare))
		handle("DELETE /api/jobs/{id}/share", s.signedIn(s.deleteShare))
		handle("GET /api/shared/{secret}", s.getJob(s.sharedJob, false))
		handle("GET /api/shared/{secret}/stems/{file}", s.getStem(s.sharedJob))
		handle("GET /api/shared/{secret}/archive", s.getArchive(s.sharedJob))
		handle("POST /api/shared/{secret}/report", s.postReport)
	}

	handle("GET /api/admin", s.admin(s.getAdmin))
	handle("GET /api/admin/users", s.admin(s.getAdminUsers))
	handle("POST /api/admin/users/{name}/block", s.setBlocked(true))
	handle("POST /api/admin/users/{name}/unblock", s.setBlocked(false))
	handle("POST /api/admin/users/{name}/link", s.admin(s.postAdminLink))
	handle("POST /api/admin/users/{name}/delete", s.admin(s.postAdminDelete))
	handle("GET /api/admin/songs/{id}", s.getJob(s.reportedJob, false))
	handle("GET /api/admin/songs/{id}/stems/{file}", s.getStem(s.reportedJob))
	handle("POST /api/admin/songs/{id}/dismiss", s.dealWith("nothing", "", s.store.DismissReports))
	handle("POST /api/admin/songs/{id}/bar", s.dealWith("link ended", store.NoticeBarred, s.store.BarReported))
	handle("POST /api/admin/songs/{id}/delete", s.dealWith("song deleted", store.NoticeDeleted, s.deleteReported))
	if s.config.Registration == RegistrationInvite {
		handle("GET /api/admin/invites", s.admin(s.getInvites))
		handle("POST /api/admin/invites", s.admin(s.postInvite))
		handle("DELETE /api/admin/invites/{id}", s.admin(s.deleteInvite))
	}

	// Refuses requests that another site made a visitor's browser send.
	protected := http.NewCrossOriginProtection()
	if err := protected.AddTrustedOrigin(s.origin()); err != nil {
		slog.Error("trusted origin", "error", err)
	}
	return s.guard(protected.Handler(mux))
}

func (s *Server) origin() string {
	if s.secure {
		return "https://" + s.host
	}
	return "http://" + s.host
}

// Everything the page needs comes from this server, so everything else is
// forbidden. WebAssembly is needed for the pitch shifter.
const contentPolicy = "default-src 'none'; script-src 'self' 'wasm-unsafe-eval'; style-src 'self'; img-src 'self'; " +
	"font-src 'self'; connect-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'"

// guard applies to every request.
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		header := w.Header()
		header.Set("Content-Security-Policy", contentPolicy)
		header.Set("X-Content-Type-Options", "nosniff")
		header.Set("X-Frame-Options", "DENY")
		header.Set("Referrer-Policy", "same-origin")
		header.Set("Cross-Origin-Opener-Policy", "same-origin")
		header.Set("Cross-Origin-Resource-Policy", "same-origin")
		header.Set("Permissions-Policy", "camera=(), geolocation=(), microphone=(self), payment=(), usb=()")
		if s.secure {
			header.Set("Strict-Transport-Security", "max-age=31536000")
		}
		// A page on another domain that resolves to this address must not work
		// (DNS rebinding).
		if !strings.EqualFold(r.Host, s.host) {
			http.Error(w, "Unknown host. Open "+s.origin()+" instead.", http.StatusMisdirectedRequest)
			return
		}
		// Opening the page takes some 30 small files, and a whole band may do that at
		// once behind one address.
		limit := s.perIP
		if r.URL.Path == "/" || strings.HasPrefix(r.URL.Path, "/assets/") {
			limit = s.files
		}
		if !limit.allow(limitKey(clientIP(r, s.config.TrustedProxies))) {
			tooMany(w, "Too many requests. Wait a moment.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.handler.ServeHTTP(w, r) }

func tooMany(w http.ResponseWriter, message string) {
	w.Header().Set("Retry-After", "30")
	httpx.Error(w, http.StatusTooManyRequests, "too_many", message)
}

// internal logs the cause and tells the user only that something failed.
func internal(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() == nil {
		slog.Error("request failed", "method", r.Method, "route", r.Pattern, "error", err)
	}
	httpx.Error(w, http.StatusInternalServerError, "internal", "Something went wrong. Try again.")
}

// --- Background work -------------------------------------------------------

// Run processes jobs until ctx ends, then stops them. Interrupted jobs start
// again when the server comes back.
func (s *Server) Run(ctx context.Context) error {
	if err := s.store.RequeueAll(ctx); err != nil {
		return err
	}
	if err := s.store.InterruptLeads(ctx, musicai.CodeInterrupted); err != nil {
		return err
	}
	s.sweep(ctx)
	var wg sync.WaitGroup
	if s.config.MusicAI != nil {
		for range 3 { // they mostly wait for the service
			wg.Go(func() { s.leadWork(ctx) })
		}
	}
	if s.config.Mail != nil {
		for range 2 {
			wg.Go(func() { s.mailWork(ctx) })
		}
	}
	for range max(s.config.Parallel, 1) {
		wg.Go(func() { s.work(ctx) })
	}
	wg.Go(func() {
		ticker := time.NewTicker(10 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.sweep(ctx)
			}
		}
	})
	wg.Wait()
	return nil
}

func (s *Server) notify() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *Server) work(ctx context.Context) {
	ready, updatesFirst := true, false
	for ctx.Err() == nil {
		// Leave jobs in the queue while the engine is away, rather than using up
		// their attempts.
		if err := s.engine.Check(ctx); err != nil {
			if ready && ctx.Err() == nil {
				slog.Error("engine is not ready; jobs will wait", "error", err)
			}
			ready = false
			s.away.Store(true)
			s.pause(ctx)
			continue
		}
		if !ready {
			slog.Info("engine is ready again")
			ready = true
		}
		s.away.Store(false)
		// Take turns, so that neither new songs nor updates keep the others waiting.
		next, other := s.nextJob, s.nextUpdate
		if updatesFirst {
			next, other = other, next
		}
		err := next(ctx)
		if err == nil {
			updatesFirst = !updatesFirst
			continue
		}
		if errors.Is(err, store.ErrNotFound) {
			err = other(ctx)
		}
		if err == nil {
			continue
		}
		if !errors.Is(err, store.ErrNotFound) && ctx.Err() == nil {
			slog.Error("fetch next job", "error", err)
		}
		select {
		case <-ctx.Done():
		case <-s.wake:
		case <-time.After(5 * time.Second): // in case a wake-up was missed
		}
	}
}

// nextJob processes the next song in the queue, if there is one.
func (s *Server) nextJob(ctx context.Context) error {
	job, err := s.store.NextJob(ctx)
	if err == nil {
		s.notify() // there may be more for another worker
		s.process(ctx, job)
	}
	return err
}

// nextUpdate does the same for songs to be updated.
func (s *Server) nextUpdate(ctx context.Context) error {
	job, err := s.store.NextUpdate(ctx)
	if err == nil {
		s.notify()
		s.processUpdate(ctx, job)
	}
	return err
}

// pause waits before something is tried again.
func (s *Server) pause(ctx context.Context) {
	select {
	case <-ctx.Done():
	case <-time.After(cmp.Or(s.config.retry, 10*time.Second)):
	}
}

func (s *Server) process(parent context.Context, job store.Job) {
	ctx, end := s.begin(parent, job.ID, separating)
	defer end()

	start := time.Now()
	result, err := s.separate(ctx, job)
	if parent.Err() != nil {
		// Shutting down. RequeueAll picks this job up at the next start.
		return
	}
	code := ""
	if err != nil {
		if code = engine.Code(err); ctx.Err() == nil {
			slog.Error("job failed", "job", job.ID, "code", code, "error", err)
		}
	}
	// An engine that is down or full says nothing about the song: try again.
	if engine.Passing(code) {
		if err := s.store.Requeue(parent, job.ID); err != nil {
			slog.Error("requeue job", "job", job.ID, "error", err)
		}
		s.pause(parent)
		return
	}
	switch err := s.store.FinishJob(parent, job.ID, result, code); {
	case errors.Is(err, store.ErrNotFound):
		s.removeFiles(job.ID) // deleted while it was running
		return
	case err != nil:
		slog.Error("record job", "job", job.ID, "error", err)
		return
	}
	// The original upload has served its purpose.
	os.Remove(filepath.Join(s.dir, job.ID, "input"))
	slog.Info("job finished", "job", job.ID, "ok", code == "", "took", time.Since(start).Round(time.Second))
}

func (s *Server) separate(ctx context.Context, job store.Job) (engine.Result, error) {
	model, ok := catalog.Find(job.Model)
	if !ok {
		return engine.Result{}, &engine.Error{Code: engine.CodeFailed, Cause: fmt.Errorf("unknown model %q", job.Model)}
	}
	return s.engine.Separate(ctx, engine.Request{
		Input: filepath.Join(s.dir, job.ID, "input"), OutDir: filepath.Join(s.dir, job.ID),
		Model: model, Formats: stemFormats, MaxDuration: s.config.MaxDuration,
	}, func(p engine.Progress) { s.report(job.ID, separating, p) })
}

// removeFiles deletes everything stored for a job, stopping it first.
func (s *Server) removeFiles(id string) {
	s.mu.Lock()
	for _, kind := range []string{separating, leading, updating} {
		if cancel := s.running[activity{id, kind}]; cancel != nil {
			cancel()
		}
	}
	s.mu.Unlock()
	if err := os.RemoveAll(filepath.Join(s.dir, filepath.Base(id))); err != nil {
		slog.Error("remove job files", "job", id, "error", err)
	}
}

// sweep enforces the retention period and clears out files without a job.
func (s *Server) sweep(ctx context.Context) {
	expired, err := s.store.Expire(ctx)
	if err != nil {
		slog.Error("expire", "error", err)
	}
	for _, id := range expired {
		s.removeFiles(id)
	}
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		slog.Error("sweep", "error", err)
		return
	}
	// List the files first: a job created in between is then simply not seen.
	known, err := s.store.JobIDs(ctx)
	if err != nil {
		slog.Error("sweep", "error", err)
		return
	}
	keep := make(map[string]bool, len(known))
	for _, id := range known {
		keep[id] = true
	}
	for _, entry := range entries {
		// Uploads have files before they have a job, so leave recent ones.
		if info, err := entry.Info(); err == nil && !keep[entry.Name()] && time.Since(info.ModTime()) > time.Hour {
			slog.Info("removing leftover files", "name", entry.Name())
			os.RemoveAll(filepath.Join(s.dir, entry.Name()))
		}
	}
	if len(expired) > 0 {
		slog.Info("expired jobs removed", "count", len(expired))
	}
}
