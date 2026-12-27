package web

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/pcmerc/extractor-tractor/internal/auth"
	"github.com/pcmerc/extractor-tractor/internal/catalog"
	"github.com/pcmerc/extractor-tractor/internal/httpx"
	"github.com/pcmerc/extractor-tractor/internal/musicai"
	"github.com/pcmerc/extractor-tractor/internal/store"
)

// Usernames are plain ASCII, so that no two can look alike.
var username = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{2,31}$`)

// ValidUsername reports whether name may be used for an account.
func ValidUsername(name string) bool { return username.MatchString(name) }

// The __Host- prefix makes browsers insist that the cookie is secure and set by
// exactly this host. It cannot be used on http://localhost.
func (s *Server) cookieName() string {
	if s.secure {
		return "__Host-session"
	}
	return "session"
}

func (s *Server) setCookie(w http.ResponseWriter, value string, age time.Duration) {
	http.SetCookie(w, &http.Cookie{
		Name: s.cookieName(), Value: value, Path: "/", MaxAge: int(age.Seconds()),
		HttpOnly: true, Secure: s.secure, SameSite: http.SameSiteStrictMode,
	})
}

func (s *Server) sessionSecret(r *http.Request) string {
	cookie, err := r.Cookie(s.cookieName())
	if err != nil {
		return ""
	}
	return cookie.Value
}

func (s *Server) currentUser(r *http.Request) (store.User, error) {
	secret := s.sessionSecret(r)
	if secret == "" {
		return store.User{}, store.ErrNotFound
	}
	return s.store.SessionUser(r.Context(), secret)
}

// signedIn wraps handlers that need a user.
func (s *Server) signedIn(handler func(http.ResponseWriter, *http.Request, store.User)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if user, ok := s.requireUser(w, r); ok {
			handler(w, r, user)
		}
	}
}

// requireUser returns the signed-in user, or answers the request with an error.
func (s *Server) requireUser(w http.ResponseWriter, r *http.Request) (store.User, bool) {
	user, err := s.currentUser(r)
	switch {
	case errors.Is(err, store.ErrNotFound):
		httpx.Error(w, http.StatusUnauthorized, "signed_out", "Sign in to continue.")
	case err != nil:
		internal(w, r, err)
	}
	return user, err == nil
}

type sessionInfo struct {
	User         string          `json:"user"`
	Registration string          `json:"registration"`
	Sharing      string          `json:"sharing"`
	Models       []catalog.Model `json:"models"`
	Coach        string          `json:"coach"`       // who answers; empty when off
	MusicAI      float64         `json:"music_ai"`    // its price per minute in dollars; zero when off
	Mail         bool            `json:"mail"`        // whether a link to a new password can come by mail
	Recoverable  bool            `json:"recoverable"` // whether the user could get back in without the password
	Notices      []noticeView    `json:"notices,omitempty"`
	Admin        bool            `json:"admin"`
	Reported     int             `json:"reported"` // songs that an admin should look at
	Limits       struct {
		UploadMB int `json:"upload_mb"`
		Minutes  int `json:"minutes"`
		Active   int `json:"active"`
		Daily    int `json:"daily"`
		Stored   int `json:"stored"`
		Kept     int `json:"kept"`
		KeepDays int `json:"keep_days"`
		Password int `json:"password"`
	} `json:"limits"`
}

// sendSession tells the page who is signed in, if anybody is, and what there is.
func (s *Server) sendSession(w http.ResponseWriter, r *http.Request, user store.User) {
	info := sessionInfo{User: user.Username, Registration: s.config.Registration, Sharing: s.config.Sharing, Models: catalog.Models, Mail: s.config.Mail != nil}
	if user.ID != 0 {
		if s.config.Coach != nil {
			info.Coach = s.config.Coach.Where
		}
		if s.config.MusicAI != nil {
			info.MusicAI = musicai.PerMinute
		}
		security, err := s.store.Security(r.Context(), user.ID)
		if err != nil {
			internal(w, r, err)
			return
		}
		info.Recoverable = security.Recoverable()
		if info.Notices, err = s.notices(r.Context(), user); err != nil {
			internal(w, r, err)
			return
		}
		if info.Admin, err = s.store.IsAdmin(r.Context(), user.ID); err == nil && info.Admin {
			info.Reported, err = s.store.Reported(r.Context())
		}
		if err != nil {
			internal(w, r, err)
			return
		}
	}
	info.Limits.UploadMB = int(s.config.MaxUpload >> 20)
	info.Limits.Minutes = int(s.config.MaxDuration.Minutes())
	info.Limits.Active = s.config.Quota.Active
	info.Limits.Daily = s.config.Quota.Daily
	info.Limits.Stored = s.config.Quota.Stored
	info.Limits.Kept = s.config.Quota.Kept
	info.Limits.KeepDays = int(s.config.Quota.KeepFor.Hours() / 24)
	info.Limits.Password = auth.MinPassword
	httpx.JSON(w, http.StatusOK, info)
}

func (s *Server) getSession(w http.ResponseWriter, r *http.Request) {
	user, err := s.currentUser(r)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		internal(w, r, err)
		return
	}
	s.sendSession(w, r, user)
}

func badRequest(w http.ResponseWriter, message string) {
	httpx.Error(w, http.StatusBadRequest, "bad_request", message)
}

// hashing bounds how long a request may wait for its turn to check a password.
func hashing(r *http.Request) (context.Context, context.CancelFunc) {
	return context.WithTimeout(r.Context(), 10*time.Second)
}

func (s *Server) postRegister(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r, s.config.TrustedProxies)
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Invite   string `json:"invite"`
		Agreed   bool   `json:"agreed"`
	}
	if err := httpx.ReadJSON(w, r, &body); err != nil {
		badRequest(w, "That request could not be read.")
		return
	}
	if s.config.Registration == RegistrationClosed {
		httpx.Error(w, http.StatusForbidden, "closed", "New accounts are closed here.")
		return
	}
	if !ValidUsername(body.Username) {
		badRequest(w, "Usernames have 3 to 32 letters, digits, dashes or underscores, and start with a letter or digit.")
		return
	}
	if err := auth.CheckPassword(body.Password, body.Username); err != nil {
		badRequest(w, err.Error())
		return
	}
	if !body.Agreed {
		badRequest(w, "Confirm that you will only upload recordings you have the right to use.")
		return
	}
	// Only complete attempts count, so typing mistakes do not use them up.
	if !s.register.allow(limitKey(ip)) {
		tooMany(w, "Too many new accounts from your network. Try again later.")
		return
	}
	invite := strings.TrimSpace(body.Invite)
	if s.config.Registration == RegistrationInvite {
		ok, err := s.store.InviteValid(r.Context(), invite)
		if err != nil {
			internal(w, r, err)
			return
		}
		if !ok {
			httpx.Error(w, http.StatusForbidden, "invite", "That invite code is not valid. It may have expired or been used.")
			return
		}
	} else {
		invite = ""
	}
	ctx, cancel := hashing(r)
	defer cancel()
	hash, err := auth.Hash(ctx, body.Password)
	if err != nil {
		tooMany(w, "The server is busy. Try again in a moment.")
		return
	}
	user, err := s.store.CreateUser(r.Context(), body.Username, hash, invite)
	switch {
	case errors.Is(err, store.ErrTaken):
		httpx.Error(w, http.StatusConflict, "taken", "That username is taken.")
		return
	case errors.Is(err, store.ErrInvite):
		httpx.Error(w, http.StatusForbidden, "invite", "That invite code is not valid. It may have expired or been used.")
		return
	case err != nil:
		internal(w, r, err)
		return
	}
	slog.Info("account created", "user", user.Username, "ip", ip)
	s.startSession(w, r, user)
}

func (s *Server) startSession(w http.ResponseWriter, r *http.Request, user store.User) {
	// Never keep a session from before signing in.
	if old := s.sessionSecret(r); old != "" {
		if err := s.store.DeleteSession(r.Context(), old); err != nil {
			internal(w, r, err)
			return
		}
	}
	secret, err := s.store.CreateSession(r.Context(), user.ID)
	if err != nil {
		internal(w, r, err)
		return
	}
	s.setCookie(w, secret, store.SessionMax)
	s.dropKey(w)
	s.sendSession(w, r, user)
}

func (s *Server) postLogin(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r, s.config.TrustedProxies)
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := httpx.ReadJSON(w, r, &body); err != nil {
		badRequest(w, "That request could not be read.")
		return
	}
	// The second limit slows down guessing one person's password from many
	// addresses. It is generous, because it also delays that person.
	if !s.signIn.allow(limitKey(ip)) || !s.signInUser.allow(strings.ToLower(body.Username)) {
		slog.Warn("sign-in throttled", "user", body.Username, "ip", ip)
		tooMany(w, "Too many attempts. Wait a minute and try again.")
		return
	}
	ctx, cancel := hashing(r)
	defer cancel()
	user, ok, err := s.checkPassword(ctx, body.Username, body.Password)
	if errors.Is(err, context.DeadlineExceeded) {
		tooMany(w, "The server is busy. Try again in a moment.")
		return
	}
	if err != nil {
		internal(w, r, err)
		return
	}
	if !ok {
		slog.Warn("sign-in failed", "user", body.Username, "ip", ip)
		// The same words whether or not the account exists.
		httpx.Error(w, http.StatusUnauthorized, "wrong", "Wrong username or password.")
		return
	}
	security, err := s.store.Security(r.Context(), user.ID)
	if err != nil {
		internal(w, r, err)
		return
	}
	if security.SecondStep() {
		s.askSecond(w, r, user, security)
		return
	}
	slog.Info("signed in", "user", user.Username, "ip", ip)
	s.startSession(w, r, user)
}

func (s *Server) checkPassword(ctx context.Context, name, password string) (store.User, bool, error) {
	user, err := s.store.UserByName(ctx, name)
	if errors.Is(err, store.ErrNotFound) || len(password) > 4*auth.MaxPassword {
		return store.User{}, false, auth.VerifyNobody(ctx, "x")
	}
	if err != nil {
		return store.User{}, false, err
	}
	ok, err := auth.Verify(ctx, password, user.Password)
	return user, ok && !user.Disabled, err
}

func (s *Server) postLogout(w http.ResponseWriter, r *http.Request) {
	if secret := s.sessionSecret(r); secret != "" {
		if err := s.store.DeleteSession(r.Context(), secret); err != nil {
			internal(w, r, err)
			return
		}
	}
	s.setCookie(w, "", -time.Second)
	s.dropKey(w)
	// Also drop recordings from the browser's cache.
	w.Header().Set("Clear-Site-Data", `"cache", "storage"`)
	w.WriteHeader(http.StatusNoContent)
}

// confirm asks for the current password before a sensitive change.
func (s *Server) confirm(w http.ResponseWriter, r *http.Request, user store.User, password string) bool {
	if !s.signInUser.allow(strings.ToLower(user.Username)) {
		tooMany(w, "Too many attempts. Wait a minute and try again.")
		return false
	}
	ctx, cancel := hashing(r)
	defer cancel()
	_, ok, err := s.checkPassword(ctx, user.Username, password)
	if err != nil {
		internal(w, r, err)
		return false
	}
	if !ok {
		httpx.Error(w, http.StatusForbidden, "wrong", "Your current password is not right.")
	}
	return ok
}

func (s *Server) postPassword(w http.ResponseWriter, r *http.Request, user store.User) {
	var body struct {
		Current string `json:"current"`
		New     string `json:"new"`
	}
	if err := httpx.ReadJSON(w, r, &body); err != nil {
		badRequest(w, "That request could not be read.")
		return
	}
	if err := auth.CheckPassword(body.New, user.Username); err != nil {
		badRequest(w, err.Error())
		return
	}
	if !s.confirm(w, r, user, body.Current) {
		return
	}
	ctx, cancel := hashing(r)
	defer cancel()
	hash, err := auth.Hash(ctx, body.New)
	if err != nil {
		tooMany(w, "The server is busy. Try again in a moment.")
		return
	}
	if err := s.store.SetPassword(r.Context(), user.ID, hash, s.sessionSecret(r)); err != nil {
		internal(w, r, err)
		return
	}
	slog.Info("password changed", "user", user.Username)
	s.tell(r.Context(), user, "The password of your account was changed.")
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) postDeleteAccount(w http.ResponseWriter, r *http.Request, user store.User) {
	var body struct {
		Password string `json:"password"`
	}
	if err := httpx.ReadJSON(w, r, &body); err != nil {
		badRequest(w, "That request could not be read.")
		return
	}
	if !s.confirm(w, r, user, body.Password) {
		return
	}
	jobs, err := s.store.DeleteUser(r.Context(), user.ID)
	if err != nil {
		internal(w, r, err)
		return
	}
	for _, id := range jobs {
		s.removeFiles(id)
	}
	slog.Info("account deleted", "user", user.Username)
	s.setCookie(w, "", -time.Second)
	s.dropKey(w)
	w.Header().Set("Clear-Site-Data", `"cache", "storage"`)
	w.WriteHeader(http.StatusNoContent)
}
