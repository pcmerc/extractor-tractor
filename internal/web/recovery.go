package web

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/pcmerc/extractor-tractor/internal/auth"
	"github.com/pcmerc/extractor-tractor/internal/httpx"
	"github.com/pcmerc/extractor-tractor/internal/mail"
	"github.com/pcmerc/extractor-tractor/internal/store"
)

// How users get back in without their password: with a recovery code that they wrote
// down, or with a link that they get by mail or from an admin. Either allows a new
// password and nothing else, so a second step stays necessary.

// Mailer sends messages.
type Mailer interface {
	Send(ctx context.Context, to, subject, text string) error
}

const (
	resetTime   = 30 * time.Minute // for a link in a mail
	confirmTime = 24 * time.Hour   // to confirm an address
	mailsDay    = 10               // to confirm addresses, per user
)

// --- Mail --------------------------------------------------------------------

// post sends a message in the background. Whoever made us send it can't tell from the
// answer whether there was one.
func (s *Server) post(work func(context.Context)) {
	if s.config.Mail == nil {
		return
	}
	select {
	case s.letters <- work:
	default:
		slog.Error("too many messages are waiting to be sent, one is lost")
	}
}

// mailWork sends messages one after the other.
func (s *Server) mailWork(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case work := <-s.letters:
			work(ctx)
		}
	}
}

// send tries more than once, because many mail servers refuse strangers at first.
func (s *Server) send(ctx context.Context, to, subject, text string) {
	for attempt := 1; ; attempt++ {
		err := s.config.Mail.Send(ctx, to, subject, text)
		if err == nil || ctx.Err() != nil {
			return
		}
		slog.Error("send a message", "attempt", attempt, "error", err) // not to whom
		if attempt == 3 {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Duration(attempt) * 5 * time.Second):
		}
	}
}

func (s *Server) footer() string {
	return "\n\n-- \nExtractor Tractor at " + s.origin() + "\n"
}

// tell sends news about an account to its confirmed address, if it has one: something
// that the user probably did.
func (s *Server) tell(ctx context.Context, user store.User, news string) {
	s.tellAt(s.addressOf(ctx, user), user, news)
}

func (s *Server) tellAt(address string, user store.User, news string) {
	s.announceAt(address, user, "News about your account", news+"\n\nIf this was you, there is nothing to do. If not, set a new password at "+
		s.origin()+"/#/reset and then check what is set up under your user name.")
}

// announce does the same for something that an admin or somebody else did.
func (s *Server) announce(ctx context.Context, user store.User, subject, text string) {
	s.announceAt(s.addressOf(ctx, user), user, subject, text)
}

func (s *Server) announceAt(address string, user store.User, subject, text string) {
	if address != "" {
		s.post(func(ctx context.Context) {
			s.send(ctx, address, subject, "Hello "+user.Username+",\n\n"+text+s.footer())
		})
	}
}

// addressOf returns the confirmed address of a user, or nothing if there is none or
// no way to send anything there.
func (s *Server) addressOf(ctx context.Context, user store.User) string {
	if s.config.Mail == nil {
		return ""
	}
	security, err := s.store.Security(ctx, user.ID)
	if err != nil {
		slog.Error("find the address for a message", "error", err)
	}
	return security.Email
}

// --- A new password ------------------------------------------------------------

// postResetRequest sends links to everybody with this address. The answer is always
// the same.
func (s *Server) postResetRequest(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r, s.config.TrustedProxies)
	var body struct {
		Address string `json:"address"`
	}
	if err := httpx.ReadJSON(w, r, &body); err != nil || !mail.ValidAddress(strings.TrimSpace(body.Address)) {
		badRequest(w, "That doesn't look like an e-mail address.")
		return
	}
	if !s.resets.allow(limitKey(ip)) {
		tooMany(w, "Too many attempts. Wait some minutes and try again.")
		return
	}
	address := strings.TrimSpace(body.Address)
	// Nobody's mailbox can be flooded. That the limit is reached stays between us.
	if s.addresses.allow(strings.ToLower(address)) {
		s.post(func(ctx context.Context) { s.sendResets(ctx, address) })
	} else {
		slog.Warn("too many links to a new password for one address", "ip", ip)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) sendResets(ctx context.Context, address string) {
	users, err := s.store.UsersByEmail(ctx, address)
	if err != nil {
		slog.Error("find accounts for an address", "error", err)
		return
	}
	if len(users) == 0 {
		return
	}
	var links strings.Builder
	for _, user := range users {
		link, err := s.resetLink(ctx, user, "mail", resetTime)
		if err != nil {
			slog.Error("make a link to a new password", "error", err)
			return
		}
		fmt.Fprintf(&links, "\n\n%s:\n%s", user.Username, link)
		slog.Info("link to a new password sent", "user", user.Username)
	}
	s.send(ctx, address, "Choose a new password", "Hello,\n\nsomebody asked for a new password for the accounts with this address. To choose one, open the link of the account within "+
		"30 minutes:"+links.String()+"\n\nIf that wasn't you, there is nothing to do. The password stays as it is."+s.footer())
}

// resetLink makes a link with which a user can choose a new password. The secret is
// behind the #, so no proxy or log ever sees it.
func (s *Server) resetLink(ctx context.Context, user store.User, by string, valid time.Duration) (string, error) {
	token, err := s.store.CreateToken(ctx, user.ID, store.TokenReset, by, valid)
	return s.origin() + "/#/reset/" + token, err
}

func linkOver(w http.ResponseWriter) {
	httpx.Error(w, http.StatusNotFound, "link", "This link has expired or has been used. Ask for a new one.")
}

// postResetCheck tells whoever has a link whose password it changes.
func (s *Server) postResetCheck(w http.ResponseWriter, r *http.Request) {
	s.checkLink(w, r, store.TokenReset)
}

// postEmailCheck does the same for a link that confirms an address.
func (s *Server) postEmailCheck(w http.ResponseWriter, r *http.Request) {
	s.checkLink(w, r, store.TokenEmail)
}

func (s *Server) checkLink(w http.ResponseWriter, r *http.Request, kind string) {
	var body struct {
		Token string `json:"token"`
	}
	if err := httpx.ReadJSON(w, r, &body); err != nil {
		badRequest(w, "That request could not be read.")
		return
	}
	user, data, err := s.store.Token(r.Context(), body.Token, kind)
	if errors.Is(err, store.ErrNotFound) {
		linkOver(w)
		return
	}
	if err != nil {
		internal(w, r, err)
		return
	}
	view := map[string]string{"user": user.Username}
	if kind == store.TokenEmail {
		view["address"] = data
	}
	httpx.JSON(w, http.StatusOK, view)
}

// postReset sets a new password, for whoever has a link or a recovery code. It doesn't
// sign in.
func (s *Server) postReset(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r, s.config.TrustedProxies)
	var body struct {
		Token    string `json:"token"`
		Username string `json:"username"`
		Code     string `json:"code"`
		Password string `json:"password"`
	}
	if err := httpx.ReadJSON(w, r, &body); err != nil {
		badRequest(w, "That request could not be read.")
		return
	}
	if !s.signIn.allow(limitKey(ip)) {
		tooMany(w, "Too many attempts. Wait a minute and try again.")
		return
	}
	var user store.User
	var err error
	if body.Token != "" {
		user, _, err = s.store.Token(r.Context(), body.Token, store.TokenReset)
	} else {
		user, err = s.store.RecoveryCodeUser(r.Context(), body.Username, body.Code)
	}
	over := func() {
		if body.Token != "" {
			linkOver(w)
			return
		}
		slog.Warn("recovery failed", "user", body.Username, "ip", ip)
		// The same words whether or not the account exists.
		httpx.Error(w, http.StatusUnauthorized, "wrong", "Wrong username or recovery code.")
	}
	if errors.Is(err, store.ErrNotFound) {
		over()
		return
	}
	if err != nil {
		internal(w, r, err)
		return
	}
	if err := auth.CheckPassword(body.Password, user.Username); err != nil {
		badRequest(w, err.Error())
		return
	}
	ctx, cancel := hashing(r)
	defer cancel()
	hash, err := auth.Hash(ctx, body.Password)
	if err != nil {
		tooMany(w, "The server is busy. Try again in a moment.")
		return
	}
	switch _, err := s.store.ResetPassword(r.Context(), body.Token, user.ID, body.Code, hash); {
	case errors.Is(err, store.ErrNotFound):
		over() // somebody was quicker
		return
	case err != nil:
		internal(w, r, err)
		return
	}
	slog.Info("password reset", "user", user.Username, "ip", ip, "with a link", body.Token != "")
	how := "with a recovery code"
	if body.Token != "" {
		how = "with a link"
	}
	s.tell(r.Context(), user, "The password of your account was changed "+how+".")
	s.setCookie(w, "", -time.Second)
	s.dropKey(w)
	w.WriteHeader(http.StatusNoContent)
}

// --- The address ---------------------------------------------------------------

// postEmail sends a link to an address, which counts only once somebody opened it.
func (s *Server) postEmail(w http.ResponseWriter, r *http.Request, user store.User) {
	var body struct {
		Address  string `json:"address"`
		Password string `json:"password"`
	}
	if err := httpx.ReadJSON(w, r, &body); err != nil || !mail.ValidAddress(strings.TrimSpace(body.Address)) {
		badRequest(w, "That doesn't look like an e-mail address.")
		return
	}
	if !s.confirm(w, r, user, body.Password) {
		return
	}
	address := strings.TrimSpace(body.Address)
	if err := s.store.Use(r.Context(), user.ID, "mail", mailsDay); err != nil {
		s.quotaOr(w, r, err)
		return
	}
	if !s.addresses.allow(strings.ToLower(address)) {
		tooMany(w, "Too many messages to this address. Try again later.")
		return
	}
	token, err := s.store.CreateToken(r.Context(), user.ID, store.TokenEmail, address, confirmTime)
	if err != nil {
		internal(w, r, err)
		return
	}
	// The user waits for this one, so they can hear that it failed.
	if err := s.config.Mail.Send(r.Context(), address, "Confirm your address", "Hello,\n\nsomebody wants to use this address for the account "+user.Username+
		". If that was you, open this link within a day:\n\n"+s.origin()+"/#/email/"+token+
		"\n\nIf not, there is nothing to do, and you won't hear from us again."+s.footer()); err != nil {
		slog.Error("send a message to confirm an address", "user", user.Username, "error", err)
		httpx.Error(w, http.StatusBadGateway, "mail", "The message couldn't be sent. Check the address, or try again later.")
		return
	}
	slog.Info("address to be confirmed", "user", user.Username)
	w.WriteHeader(http.StatusNoContent)
}

// postEmailConfirm is for whoever opened the link, on any device.
func (s *Server) postEmailConfirm(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Token string `json:"token"`
	}
	if err := httpx.ReadJSON(w, r, &body); err != nil {
		badRequest(w, "That request could not be read.")
		return
	}
	user, address, before, err := s.store.ConfirmEmail(r.Context(), body.Token)
	if errors.Is(err, store.ErrNotFound) {
		linkOver(w)
		return
	}
	if err != nil {
		internal(w, r, err)
		return
	}
	slog.Info("address confirmed", "user", user.Username, "first", before == "")
	if before != "" && !strings.EqualFold(before, address) {
		s.tellAt(before, user, "Your account has another e-mail address now. You won't get messages here any more.")
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) deleteEmail(w http.ResponseWriter, r *http.Request, user store.User) {
	security, err := s.store.Security(r.Context(), user.ID)
	if err == nil {
		err = s.store.RemoveEmail(r.Context(), user.ID)
	}
	if err != nil {
		internal(w, r, err)
		return
	}
	slog.Info("address removed", "user", user.Username)
	s.tellAt(security.Email, user, "Your e-mail address was removed from your account. You won't get messages here any more.")
	w.WriteHeader(http.StatusNoContent)
}
