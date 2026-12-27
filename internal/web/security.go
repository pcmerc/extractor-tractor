package web

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"rsc.io/qr"

	"github.com/pcmerc/extractor-tractor/internal/auth"
	"github.com/pcmerc/extractor-tractor/internal/httpx"
	"github.com/pcmerc/extractor-tractor/internal/store"
)

// The second step after the password, and what a user can set up for their account.

const (
	secondTime     = 5 * time.Minute  // to do the second step
	secondAttempts = 10               // then the password is asked for again
	setupTime      = 10 * time.Minute // to set up an app or a passkey
)

// passkeySite says where passkeys belong, or returns nil when browsers can't use them:
// they need a name.
func passkeySite(public *url.URL) *auth.Site {
	host := strings.ToLower(public.Hostname())
	if _, err := netip.ParseAddr(host); err == nil {
		return nil
	}
	origin := public.Scheme + "://" + host
	if port := public.Port(); port != "" && port != map[string]string{"http": "80", "https": "443"}[public.Scheme] {
		origin += ":" + port
	}
	return &auth.Site{ID: host, Origin: origin}
}

// --- Signing in --------------------------------------------------------------

func (s *Server) secondCookie(value string, age time.Duration) *http.Cookie {
	name := "second"
	if s.secure {
		name = "__Host-second"
	}
	return &http.Cookie{Name: name, Value: value, Path: "/", MaxAge: int(age.Seconds()), HttpOnly: true, Secure: s.secure, SameSite: http.SameSiteStrictMode}
}

type passkeyRef struct {
	ID         auth.Bytes `json:"id"`
	Transports []string   `json:"transports,omitempty"`
}

func passkeyRefs(keys []store.Passkey) []passkeyRef {
	refs := []passkeyRef{}
	for _, key := range keys {
		refs = append(refs, passkeyRef{key.ID, key.Transports})
	}
	return refs
}

type passkeyQuestion struct {
	Challenge auth.Bytes   `json:"challenge"`
	Site      string       `json:"site"`
	Passkeys  []passkeyRef `json:"passkeys"`
}

type secondView struct {
	Authenticator bool             `json:"authenticator"`
	Passkey       *passkeyQuestion `json:"passkey,omitempty"`
}

// secondChallenge is what a passkey has to sign for this sign-in. It comes from the
// cookie, so nobody else can know it and there is nothing to store.
func secondChallenge(secret string) []byte {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("passkey"))
	return mac.Sum(nil)
}

// askSecond answers a right password with the question for the second step. There is
// no session yet.
func (s *Server) askSecond(w http.ResponseWriter, r *http.Request, user store.User, security store.Security) {
	secret, err := s.store.CreateToken(r.Context(), user.ID, store.TokenSecond, "", secondTime)
	if err != nil {
		internal(w, r, err)
		return
	}
	view := secondView{Authenticator: security.Authenticator}
	if s.site != nil && len(security.Passkeys) > 0 {
		view.Passkey = &passkeyQuestion{secondChallenge(secret), s.site.ID, passkeyRefs(security.Passkeys)}
	}
	http.SetCookie(w, s.secondCookie(secret, secondTime))
	httpx.JSON(w, http.StatusOK, map[string]secondView{"second": view})
}

// errWrong means that a second step didn't fit, and the reason is nobody's business.
var errWrong = errors.New("wrong second step")

// postSecond finishes a sign-in with a passkey, a code from an app or a recovery code.
func (s *Server) postSecond(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r, s.config.TrustedProxies)
	var body struct {
		Code    string             `json:"code"`
		Passkey *auth.PasskeyProof `json:"passkey"`
	}
	if err := httpx.ReadJSON(w, r, &body); err != nil {
		badRequest(w, "That request could not be read.")
		return
	}
	if !s.signIn.allow(limitKey(ip)) {
		tooMany(w, "Too many attempts. Wait a minute and try again.")
		return
	}
	again := func() {
		http.SetCookie(w, s.secondCookie("", -time.Second))
		httpx.Error(w, http.StatusUnauthorized, "again", "That took too long or was wrong too often. Start again with your password.")
	}
	cookie, err := r.Cookie(s.secondCookie("", 0).Name)
	if err != nil {
		again()
		return
	}
	user, err := s.store.TryToken(r.Context(), cookie.Value, store.TokenSecond, secondAttempts)
	if errors.Is(err, store.ErrNotFound) {
		again()
		return
	}
	if err != nil {
		internal(w, r, err)
		return
	}
	switch err := s.checkSecond(r.Context(), user, secondChallenge(cookie.Value), body.Code, body.Passkey); {
	case errors.Is(err, store.ErrQuota):
		tooMany(w, "Too many attempts. Wait a minute, or use a recovery code.")
		return
	case errors.Is(err, store.ErrLocked):
		httpx.Error(w, http.StatusForbidden, "locked", "Too many codes from the app were wrong. Use a recovery code or a passkey.")
		return
	case errors.Is(err, errWrong):
		slog.Warn("second step failed", "user", user.Username, "ip", ip, "error", err)
		// Anybody mistypes a code now and then.
		if !s.mistakes.allow(user.Username) && s.warnings.allow(user.Username) {
			s.tell(r.Context(), user, "Somebody entered the right password for your account, but failed at the second step. If that wasn't you, choose a new password.")
		}
		httpx.Error(w, http.StatusUnauthorized, "wrong", "That didn't fit. Try again.")
		return
	case err != nil:
		internal(w, r, err)
		return
	}
	// Only one request can finish it.
	if _, _, err := s.store.UseToken(r.Context(), cookie.Value, store.TokenSecond); errors.Is(err, store.ErrNotFound) {
		again()
		return
	} else if err != nil {
		internal(w, r, err)
		return
	}
	http.SetCookie(w, s.secondCookie("", -time.Second))
	slog.Info("signed in", "user", user.Username, "ip", ip, "second step", true)
	s.startSession(w, r, user)
}

func (s *Server) checkSecond(ctx context.Context, user store.User, challenge []byte, code string, proof *auth.PasskeyProof) error {
	if proof != nil {
		return s.checkPasskey(ctx, user, challenge, *proof)
	}
	if code = auth.CleanCode(code); len(code) != 6 {
		err := s.store.UseRecoveryCode(ctx, user.ID, code)
		if errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("%w: no such recovery code", errWrong)
		}
		if err == nil {
			slog.Info("recovery code used to sign in", "user", user.Username)
			s.tell(ctx, user, "A recovery code was used to sign in to your account.")
		}
		return err
	}
	if !s.codes.allow(user.Username) {
		return store.ErrQuota
	}
	sealed, err := s.store.Authenticator(ctx, user.ID)
	if errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("%w: there is no app", errWrong)
	}
	if err != nil {
		return err
	}
	secret, err := s.secrets.Open(nil, nil, sealed, authenticatorOf(user))
	if err != nil {
		return fmt.Errorf("read the secret of an authenticator app, which needs the secrets.key that it was made with: %w", err)
	}
	period, ok := auth.CheckTOTP(secret, code, time.Now())
	if !ok {
		return errors.Join(fmt.Errorf("%w: wrong code", errWrong), s.store.FailAuthenticator(ctx, user.ID))
	}
	if err := s.store.UseAuthenticator(ctx, user.ID, period); errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("%w: a code was used twice", errWrong)
	} else if err != nil {
		return err
	}
	return nil
}

func (s *Server) checkPasskey(ctx context.Context, user store.User, challenge []byte, proof auth.PasskeyProof) error {
	security, err := s.store.Security(ctx, user.ID)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(security.Passkeys, func(key store.Passkey) bool { return string(key.ID) == string(proof.ID) })
	if i < 0 || s.site == nil {
		return fmt.Errorf("%w: unknown passkey", errWrong)
	}
	key := security.Passkeys[i].Passkey
	count, err := s.site.Verify(challenge, key, proof)
	if err != nil {
		return fmt.Errorf("%w: %w", errWrong, err)
	}
	if err := s.store.UsePasskey(ctx, user.ID, key, count); errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("%w: a passkey was used twice at once", errWrong)
	} else if err != nil {
		return err
	}
	return nil
}

// authenticatorOf ties an encrypted secret to one account.
func authenticatorOf(user store.User) []byte {
	return fmt.Appendf(nil, "authenticator of %d %d", user.ID, user.CreatedAt.Unix())
}

// --- Setting up ----------------------------------------------------------------

type passkeyView struct {
	ID        auth.Bytes `json:"id"`
	Name      string     `json:"name"`
	CreatedAt time.Time  `json:"created_at"`
	UsedAt    *time.Time `json:"used_at,omitempty"`
}

type accountView struct {
	Mail          bool          `json:"mail"` // whether this server can send any
	Email         string        `json:"email"`
	RecoveryCodes int           `json:"recovery_codes"` // unused ones
	Authenticator bool          `json:"authenticator"`
	CanPasskeys   bool          `json:"can_passkeys"`
	Passkeys      []passkeyView `json:"passkeys"`
}

// getAccount says what the user has set up.
func (s *Server) getAccount(w http.ResponseWriter, r *http.Request, user store.User) {
	security, err := s.store.Security(r.Context(), user.ID)
	if err != nil {
		internal(w, r, err)
		return
	}
	view := accountView{Mail: s.config.Mail != nil, Email: security.Email, RecoveryCodes: security.RecoveryCodes, Authenticator: security.Authenticator, CanPasskeys: s.site != nil, Passkeys: []passkeyView{}}
	for _, key := range security.Passkeys {
		one := passkeyView{ID: key.ID, Name: key.Name, CreatedAt: key.CreatedAt}
		if !key.UsedAt.IsZero() {
			one.UsedAt = &key.UsedAt
		}
		view.Passkeys = append(view.Passkeys, one)
	}
	httpx.JSON(w, http.StatusOK, view)
}

// withPassword wraps changes that need nothing but the password again.
func (s *Server) withPassword(handler func(http.ResponseWriter, *http.Request, store.User)) http.HandlerFunc {
	return s.signedIn(func(w http.ResponseWriter, r *http.Request, user store.User) {
		var body struct {
			Password string `json:"password"`
		}
		if err := httpx.ReadJSON(w, r, &body); err != nil {
			badRequest(w, "That request could not be read.")
			return
		}
		if s.confirm(w, r, user, body.Password) {
			handler(w, r, user)
		}
	})
}

// postCodes makes new recovery codes. This answer is the only place where they are.
func (s *Server) postCodes(w http.ResponseWriter, r *http.Request, user store.User) {
	codes, err := s.store.NewRecoveryCodes(r.Context(), user.ID, false)
	if err != nil {
		internal(w, r, err)
		return
	}
	slog.Info("recovery codes made", "user", user.Username)
	s.tell(r.Context(), user, "New recovery codes were made for your account. Older ones don't work any more.")
	sendCodes(w, codes)
}

func sendCodes(w http.ResponseWriter, codes []string) {
	w.Header().Set("Cache-Control", "no-store")
	httpx.JSON(w, http.StatusOK, map[string][]string{"codes": codes})
}

// startAuthenticator makes a secret for an app. Nothing changes until a code shows
// that the app has it.
func (s *Server) startAuthenticator(w http.ResponseWriter, r *http.Request, user store.User) {
	secret := auth.NewTOTPSecret()
	sealed := base64.StdEncoding.EncodeToString(s.secrets.Seal(nil, nil, secret, authenticatorOf(user)))
	token, err := s.store.CreateToken(r.Context(), user.ID, store.TokenAuthenticator, sealed, setupTime)
	if err != nil {
		internal(w, r, err)
		return
	}
	link := auth.TOTPLink(secret, "Extractor Tractor", user.Username+"@"+s.host)
	code, err := qr.Encode(link, qr.M)
	if err != nil {
		internal(w, r, err)
		return
	}
	rows := make([]string, code.Size)
	for y := range rows {
		var row strings.Builder
		for x := range code.Size {
			if code.Black(x, y) {
				row.WriteByte('1')
			} else {
				row.WriteByte('0')
			}
		}
		rows[y] = row.String()
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.JSON(w, http.StatusOK, struct {
		Token  string   `json:"token"`
		Secret string   `json:"secret"`
		Link   string   `json:"link"`
		Code   []string `json:"code"` // the link as a QR code, rows of 1 for black and 0 for white
	}{token, auth.TOTPText(secret), link, rows})
}

func (s *Server) postAuthenticator(w http.ResponseWriter, r *http.Request, user store.User) {
	var body struct {
		Token string `json:"token"`
		Code  string `json:"code"`
	}
	if err := httpx.ReadJSON(w, r, &body); err != nil {
		badRequest(w, "That request could not be read.")
		return
	}
	owner, data, err := s.store.Token(r.Context(), body.Token, store.TokenAuthenticator)
	if errors.Is(err, store.ErrNotFound) || err == nil && owner.ID != user.ID {
		httpx.Error(w, http.StatusConflict, "again", "That took too long. Start again.")
		return
	}
	if err != nil {
		internal(w, r, err)
		return
	}
	sealed, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		internal(w, r, err)
		return
	}
	secret, err := s.secrets.Open(nil, nil, sealed, authenticatorOf(user))
	if err != nil {
		internal(w, r, err)
		return
	}
	period, ok := auth.CheckTOTP(secret, body.Code, time.Now())
	if !ok {
		httpx.Error(w, http.StatusBadRequest, "wrong", "That code doesn't fit. Check that the clock of your phone is right, and enter the newest code.")
		return
	}
	s.addSecond(w, r, user, "Signing in now needs a code from an authenticator app.", func() error {
		if _, _, err := s.store.UseToken(r.Context(), body.Token, store.TokenAuthenticator); err != nil {
			return err
		}
		return s.store.SetAuthenticator(r.Context(), user.ID, sealed, period)
	})
}

func (s *Server) deleteAuthenticator(w http.ResponseWriter, r *http.Request, user store.User) {
	if err := s.store.RemoveAuthenticator(r.Context(), user.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
		internal(w, r, err)
		return
	}
	slog.Info("authenticator app removed", "user", user.Username)
	s.tell(r.Context(), user, "The authenticator app was removed from your account.")
	w.WriteHeader(http.StatusNoContent)
}

// addSecond turns on a second step with add. Whoever was signed in without one has to
// sign in again. Without recovery codes, losing the device would mean losing the
// account, so the first second step brings some.
func (s *Server) addSecond(w http.ResponseWriter, r *http.Request, user store.User, news string, add func() error) {
	before, err := s.store.Security(r.Context(), user.ID)
	if err != nil {
		internal(w, r, err)
		return
	}
	switch err := add(); {
	case errors.Is(err, store.ErrNotFound):
		httpx.Error(w, http.StatusConflict, "again", "That took too long. Start again.")
		return
	case errors.Is(err, store.ErrTaken):
		httpx.Error(w, http.StatusConflict, "taken", "This passkey is in use already.")
		return
	case errors.Is(err, store.ErrQuota):
		httpx.Error(w, http.StatusConflict, "passkeys", fmt.Sprintf("You can have %d passkeys. Remove another one first.", store.MaxPasskeys))
		return
	case err != nil:
		internal(w, r, err)
		return
	}
	if !before.SecondStep() {
		if err := s.store.EndSessions(r.Context(), user.ID, s.sessionSecret(r)); err != nil {
			internal(w, r, err)
			return
		}
	}
	codes, err := s.store.NewRecoveryCodes(r.Context(), user.ID, true)
	if err != nil {
		internal(w, r, err)
		return
	}
	slog.Info("second step added", "user", user.Username, "first", !before.SecondStep())
	s.tell(r.Context(), user, news)
	sendCodes(w, codes)
}

// startPasskey asks the browser for a new passkey. The challenge is a token that can
// be used once.
func (s *Server) startPasskey(w http.ResponseWriter, r *http.Request, user store.User) {
	security, err := s.store.Security(r.Context(), user.ID)
	if err != nil {
		internal(w, r, err)
		return
	}
	token, err := s.store.CreateToken(r.Context(), user.ID, store.TokenPasskey, "", setupTime)
	if err != nil {
		internal(w, r, err)
		return
	}
	// The browser keeps one passkey per number and site. The time makes it another one
	// after an account was deleted. It says nothing about the user.
	number := sha256.Sum256(fmt.Appendf(nil, "%s %d %d", s.site.ID, user.ID, user.CreatedAt.Unix()))
	w.Header().Set("Cache-Control", "no-store")
	httpx.JSON(w, http.StatusOK, struct {
		passkeyQuestion
		Token      string     `json:"token"`
		User       auth.Bytes `json:"user"`
		Algorithms []int64    `json:"algorithms"`
	}{passkeyQuestion{auth.Bytes(token), s.site.ID, passkeyRefs(security.Passkeys)}, token, number[:], auth.PasskeyAlgorithms})
}

// transports are the ways to reach a device that the standard names.
var transports = []string{"ble", "hybrid", "internal", "nfc", "smart-card", "usb"}

func (s *Server) postPasskey(w http.ResponseWriter, r *http.Request, user store.User) {
	var body struct {
		Token      string          `json:"token"`
		Name       string          `json:"name"`
		Transports []string        `json:"transports"`
		Passkey    auth.NewPasskey `json:"passkey"`
	}
	if err := httpx.ReadJSON(w, r, &body); err != nil {
		badRequest(w, "That request could not be read.")
		return
	}
	owner, _, err := s.store.UseToken(r.Context(), body.Token, store.TokenPasskey)
	if errors.Is(err, store.ErrNotFound) || err == nil && owner.ID != user.ID {
		httpx.Error(w, http.StatusConflict, "again", "That took too long. Start again.")
		return
	}
	if err != nil {
		internal(w, r, err)
		return
	}
	made, err := s.site.Create([]byte(body.Token), body.Passkey)
	if err != nil {
		slog.Warn("new passkey refused", "user", user.Username, "error", err)
		badRequest(w, "This passkey can't be used here.")
		return
	}
	key := store.Passkey{Passkey: made, Name: cmp.Or(cleanText(body.Name, 60), "Passkey")}
	for _, transport := range transports {
		if slices.Contains(body.Transports, transport) {
			key.Transports = append(key.Transports, transport)
		}
	}
	s.addSecond(w, r, user, "A passkey was added to your account. Signing in now needs a second step.", func() error { return s.store.AddPasskey(r.Context(), user.ID, key) })
}

func (s *Server) deletePasskey(w http.ResponseWriter, r *http.Request, user store.User) {
	var body struct {
		ID       auth.Bytes `json:"id"`
		Password string     `json:"password"`
	}
	if err := httpx.ReadJSON(w, r, &body); err != nil {
		badRequest(w, "That request could not be read.")
		return
	}
	if !s.confirm(w, r, user, body.Password) {
		return
	}
	if err := s.store.RemovePasskey(r.Context(), user.ID, body.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
		internal(w, r, err)
		return
	}
	slog.Info("passkey removed", "user", user.Username)
	s.tell(r.Context(), user, "A passkey was removed from your account.")
	w.WriteHeader(http.StatusNoContent)
}
