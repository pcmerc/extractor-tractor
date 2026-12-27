package web

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/pcmerc/extractor-tractor/internal/httpx"
	"github.com/pcmerc/extractor-tractor/internal/store"
)

// Admins look after accounts, invites and reports. Somebody becomes one only on the
// command line of the server. They can't see which songs people have, nor hear them,
// except for a shared song that somebody reported, until the report is dealt with.

const (
	adminLinkTime = 24 * time.Hour // for a link to a new password, which has to be handed over
	accountsPage  = 50
)

// reasons for reporting a song.
var reasons = []string{"copyright", "private", "illegal", "other"}

// --- Reports by users ---------------------------------------------------------------

// postReport takes a report about a shared song from anybody who can open it.
func (s *Server) postReport(w http.ResponseWriter, r *http.Request) {
	job, ok := s.sharedJob(w, r)
	if !ok {
		return
	}
	var body struct {
		Reason  string `json:"reason"`
		Text    string `json:"text"`
		Contact string `json:"contact"`
	}
	if err := httpx.ReadJSON(w, r, &body); err != nil || !slices.Contains(reasons, body.Reason) {
		badRequest(w, "Choose a reason.")
		return
	}
	if !s.reports.allow(limitKey(clientIP(r, s.config.TrustedProxies))) {
		tooMany(w, "You've reported several songs. Wait some minutes before the next one.")
		return
	}
	user, err := s.currentUser(r)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		internal(w, r, err)
		return
	}
	report := store.Report{Reason: body.Reason, Text: cleanLines(body.Text, 1000), Contact: cleanText(body.Contact, 200)}
	number, err := s.store.AddReport(r.Context(), job.ID, user.ID, report)
	switch {
	case errors.Is(err, store.ErrQuota):
		// An admin has enough to look at. More reports about it would change nothing.
		slog.Warn("too many reports", "job", job.ID)
	case errors.Is(err, store.ErrNotFound):
		httpx.Error(w, http.StatusNotFound, "not_found", "This song is gone already.")
		return
	case err != nil:
		internal(w, r, err)
		return
	default:
		slog.Warn("song reported", "job", job.ID, "reason", body.Reason, "reports", number)
		s.tellAdmins(r.Context())
	}
	w.WriteHeader(http.StatusNoContent)
}

// cleanLines is cleanText for more than one line.
func cleanLines(text string, limit int) string {
	var lines []string
	for line := range strings.Lines(text) {
		if line = cleanText(line, limit); line != "" {
			lines = append(lines, line)
		}
	}
	text = strings.Join(lines, "\n")
	if runes := []rune(text); len(runes) > limit {
		text = strings.TrimSpace(string(runes[:limit]))
	}
	return text
}

// tellAdmins sends them a message about new reports, but not for every single one.
func (s *Server) tellAdmins(ctx context.Context) {
	if s.config.Mail == nil || !s.reportMails.allow("") {
		return
	}
	admins, err := s.store.Admins(ctx)
	if err != nil {
		slog.Error("find the admins", "error", err)
		return
	}
	for _, admin := range admins {
		s.announce(ctx, admin, "A shared song was reported", "Somebody reported a shared song. Have a look at it:\n\n"+s.origin()+"/#/admin\n\nYou get one message per hour at most, even if there are more reports.")
	}
}

// --- Access -------------------------------------------------------------------------

func (s *Server) requireAdmin(w http.ResponseWriter, r *http.Request) (store.User, bool) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return user, false
	}
	admin, err := s.store.IsAdmin(r.Context(), user.ID)
	if err != nil {
		internal(w, r, err)
		return user, false
	}
	if !admin {
		httpx.Error(w, http.StatusNotFound, "not_found", "There is nothing here.")
	}
	return user, admin
}

func (s *Server) admin(handler func(http.ResponseWriter, *http.Request, store.User)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if user, ok := s.requireAdmin(w, r); ok {
			handler(w, r, user)
		}
	}
}

// reportedJob lets admins open a song while there is a report about it.
func (s *Server) reportedJob(w http.ResponseWriter, r *http.Request) (store.Job, bool) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return store.Job{}, false
	}
	song, err := s.store.ReportedSong(r.Context(), r.PathValue("id"))
	if err != nil {
		reportOr(w, r, err)
		return store.Job{}, false
	}
	return song.Job, true
}

func reportOr(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, store.ErrNotFound) {
		httpx.Error(w, http.StatusNotFound, "not_found", "There is no open report about this song any more.")
		return
	}
	internal(w, r, err)
}

// --- Overview and reports -------------------------------------------------------------

type reportView struct {
	Reporter string    `json:"reporter,omitempty"`
	Reason   string    `json:"reason"`
	Text     string    `json:"text,omitempty"`
	Contact  string    `json:"contact,omitempty"`
	Created  time.Time `json:"created"`
}

type reportedView struct {
	ID      string       `json:"id"`
	Title   string       `json:"title"`
	Seconds float64      `json:"seconds"`
	Shared  bool         `json:"shared"` // whether the link still works
	Owner   string       `json:"owner"`
	Admin   bool         `json:"admin"` // whether the owner is one, who can't be blocked here
	Blocked bool         `json:"blocked"`
	Reports []reportView `json:"reports"`
}

func (s *Server) getAdmin(w http.ResponseWriter, r *http.Request, _ store.User) {
	totals, err := s.store.Totals(r.Context())
	if err != nil {
		internal(w, r, err)
		return
	}
	songs, err := s.store.ReportedSongs(r.Context(), 100)
	if err != nil {
		internal(w, r, err)
		return
	}
	view := struct {
		Users    int            `json:"users"`
		Songs    int            `json:"songs"`
		Waiting  int            `json:"waiting"`
		Free     int64          `json:"free"`    // bytes on the disk
		Invites  bool           `json:"invites"` // whether they are needed to register
		Reported int            `json:"reported"`
		Reports  []reportedView `json:"reports"` // the first ones
	}{totals.Users, totals.Songs, totals.Waiting, 0, s.config.Registration == RegistrationInvite, totals.Reported, []reportedView{}}
	if view.Free, err = freeDisk(s.dir); err != nil {
		slog.Error("free disk space", "error", err)
	}
	for _, song := range songs {
		one := reportedView{ID: song.ID, Title: song.Title, Seconds: song.Result.Seconds, Shared: song.Shared, Owner: song.Owner.Username, Blocked: song.Owner.Disabled}
		if one.Admin, err = s.store.IsAdmin(r.Context(), song.Owner.ID); err != nil {
			internal(w, r, err)
			return
		}
		for _, report := range song.Reports {
			one.Reports = append(one.Reports, reportView{report.Reporter, report.Reason, report.Text, report.Contact, report.CreatedAt})
		}
		view.Reports = append(view.Reports, one)
	}
	httpx.JSON(w, http.StatusOK, view)
}

// dealWith carries out what an admin decided about a reported song. The owner hears
// about it, unless there is no notice of that kind.
func (s *Server) dealWith(decision, notice string, do func(context.Context, string) error) http.HandlerFunc {
	return s.admin(func(w http.ResponseWriter, r *http.Request, admin store.User) {
		song, err := s.store.ReportedSong(r.Context(), r.PathValue("id"))
		if err == nil {
			err = do(r.Context(), song.ID)
		}
		if err != nil {
			reportOr(w, r, err)
			return
		}
		slog.Warn("report dealt with", "admin", admin.Username, "job", song.ID, "owner", song.Owner.Username, "decision", decision)
		if notice != "" {
			s.announce(r.Context(), song.Owner, "News about a song of yours", noticeText(notice, song.Title))
		}
		w.WriteHeader(http.StatusNoContent)
	})
}

func (s *Server) deleteReported(ctx context.Context, id string) error {
	err := s.store.DeleteReported(ctx, id)
	if err == nil {
		s.removeFiles(id)
	}
	return err
}

// --- Accounts -------------------------------------------------------------------------

type adminUserView struct {
	Name       string     `json:"name"`
	Admin      bool       `json:"admin"`
	Blocked    bool       `json:"blocked"`
	SecondStep bool       `json:"second_step"`
	Email      bool       `json:"email"` // whether there is one, not which
	Created    time.Time  `json:"created"`
	Seen       *time.Time `json:"seen,omitempty"` // only the day
	Songs      int        `json:"songs"`
	Bytes      int64      `json:"bytes"`
}

func (s *Server) getAdminUsers(w http.ResponseWriter, r *http.Request, _ store.User) {
	query := r.URL.Query()
	accounts, err := s.store.Accounts(r.Context(), query.Get("search"), query.Get("after"), accountsPage+1)
	if err != nil {
		internal(w, r, err)
		return
	}
	more := len(accounts) > accountsPage
	users := []adminUserView{}
	for _, account := range accounts[:min(len(accounts), accountsPage)] {
		view := adminUserView{Name: account.Username, Admin: account.Admin, Blocked: account.Disabled, SecondStep: account.SecondStep, Email: account.Email, Created: account.CreatedAt, Songs: len(account.Jobs)}
		if !account.Seen.IsZero() {
			view.Seen = &account.Seen
		}
		for _, id := range account.Jobs {
			view.Bytes += folderSize(filepath.Join(s.dir, filepath.Base(id)))
		}
		users = append(users, view)
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"users": users, "more": more})
}

func folderSize(dir string) (size int64) {
	filepath.WalkDir(dir, func(_ string, entry fs.DirEntry, err error) error {
		if err != nil {
			return nil // it may be on its way out
		}
		if info, err := entry.Info(); err == nil && info.Mode().IsRegular() {
			size += info.Size()
		}
		return nil
	})
	return size
}

// other finds the user that an admin wants to do something to. Admins can't do
// anything to each other or to themselves, so that a stolen session of one can't lock
// out the rest.
func (s *Server) other(w http.ResponseWriter, r *http.Request) (store.User, bool) {
	user, err := s.store.UserByName(r.Context(), r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		httpx.Error(w, http.StatusNotFound, "not_found", "There is no such account.")
		return user, false
	}
	admin := false
	if err == nil {
		admin, err = s.store.IsAdmin(r.Context(), user.ID)
	}
	if err != nil {
		internal(w, r, err)
		return user, false
	}
	if admin {
		httpx.Error(w, http.StatusForbidden, "admin", "This is an admin's account. It can only be changed on the server's command line.")
		return user, false
	}
	return user, true
}

func (s *Server) setBlocked(blocked bool) http.HandlerFunc {
	return s.admin(func(w http.ResponseWriter, r *http.Request, admin store.User) {
		user, ok := s.other(w, r)
		if !ok {
			return
		}
		if err := s.store.SetDisabled(r.Context(), user.ID, blocked); err != nil {
			internal(w, r, err)
			return
		}
		slog.Warn("account blocked or unblocked", "admin", admin.Username, "user", user.Username, "blocked", blocked)
		if blocked && !user.Disabled {
			s.announce(r.Context(), user, "Your account is blocked", "Whoever runs this site has blocked your account. You can't sign in, and links to your songs don't work.")
		} else if !blocked && user.Disabled {
			s.announce(r.Context(), user, "Your account works again", "Your account is no longer blocked. You can sign in again.")
		}
		w.WriteHeader(http.StatusNoContent)
	})
}

// confirmed asks for the admin's own password before something that can't be undone,
// or that opens an account.
func (s *Server) confirmed(w http.ResponseWriter, r *http.Request, admin store.User) (store.User, bool) {
	var body struct {
		Password string `json:"password"`
	}
	if err := httpx.ReadJSON(w, r, &body); err != nil {
		badRequest(w, "That request could not be read.")
		return store.User{}, false
	}
	user, ok := s.other(w, r)
	return user, ok && s.confirm(w, r, admin, body.Password)
}

// postAdminLink makes a link with which somebody who lost everything else can choose
// a new password. The user hears about it, so that it can't happen in secret.
func (s *Server) postAdminLink(w http.ResponseWriter, r *http.Request, admin store.User) {
	user, ok := s.confirmed(w, r, admin)
	if !ok {
		return
	}
	if user.Disabled {
		httpx.Error(w, http.StatusConflict, "blocked", "This account is blocked. Unblock it first.")
		return
	}
	link, err := s.resetLink(r.Context(), user, "admin", adminLinkTime)
	if err == nil {
		err = s.store.AddNotice(r.Context(), user.ID, store.NoticeLink)
	}
	if err != nil {
		internal(w, r, err)
		return
	}
	slog.Warn("link to a new password made", "admin", admin.Username, "user", user.Username)
	s.announce(r.Context(), user, "A link to a new password", noticeText(store.NoticeLink, ""))
	w.Header().Set("Cache-Control", "no-store")
	httpx.JSON(w, http.StatusOK, map[string]string{"link": link})
}

func (s *Server) postAdminDelete(w http.ResponseWriter, r *http.Request, admin store.User) {
	user, ok := s.confirmed(w, r, admin)
	if !ok {
		return
	}
	security, err := s.store.Security(r.Context(), user.ID)
	if err != nil {
		internal(w, r, err)
		return
	}
	jobs, err := s.store.DeleteUser(r.Context(), user.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		internal(w, r, err)
		return
	}
	for _, id := range jobs {
		s.removeFiles(id)
	}
	slog.Warn("account deleted by an admin", "admin", admin.Username, "user", user.Username, "songs", len(jobs))
	s.announceAt(security.Email, user, "Your account was deleted", "Whoever runs this site has deleted your account and all songs in it.")
	w.WriteHeader(http.StatusNoContent)
}

// --- Invites ----------------------------------------------------------------------------

type inviteView struct {
	ID      string     `json:"id"`
	Note    string     `json:"note"`
	Created time.Time  `json:"created"`
	Expires time.Time  `json:"expires"`
	Used    *time.Time `json:"used,omitempty"`
	UsedBy  string     `json:"used_by,omitempty"`
}

func (s *Server) getInvites(w http.ResponseWriter, r *http.Request, _ store.User) {
	invites, err := s.store.Invites(r.Context())
	if err != nil {
		internal(w, r, err)
		return
	}
	views := []inviteView{}
	for _, invite := range invites {
		view := inviteView{ID: invite.ID, Note: invite.Note, Created: invite.CreatedAt, Expires: invite.ExpiresAt, UsedBy: invite.UsedBy}
		if !invite.UsedAt.IsZero() {
			view.Used = &invite.UsedAt
		}
		views = append(views, view)
	}
	httpx.JSON(w, http.StatusOK, views)
}

func (s *Server) postInvite(w http.ResponseWriter, r *http.Request, admin store.User) {
	var body struct {
		Note string `json:"note"`
		Days int    `json:"days"`
	}
	if err := httpx.ReadJSON(w, r, &body); err != nil || body.Days < 1 || body.Days > 90 {
		badRequest(w, "An invite can be valid for 1 to 90 days.")
		return
	}
	code, err := s.store.CreateInvite(r.Context(), cleanText(body.Note, 100), time.Duration(body.Days)*24*time.Hour)
	if err != nil {
		internal(w, r, err)
		return
	}
	slog.Info("invite made", "admin", admin.Username)
	w.Header().Set("Cache-Control", "no-store")
	httpx.JSON(w, http.StatusCreated, map[string]string{"code": code})
}

func (s *Server) deleteInvite(w http.ResponseWriter, r *http.Request, admin store.User) {
	if err := s.store.DeleteInvite(r.Context(), r.PathValue("id")); errors.Is(err, store.ErrNotFound) {
		httpx.Error(w, http.StatusNotFound, "not_found", "Somebody has used this invite already, or it is gone.")
		return
	} else if err != nil {
		internal(w, r, err)
		return
	}
	slog.Info("invite deleted", "admin", admin.Username)
	w.WriteHeader(http.StatusNoContent)
}

// --- Notices ------------------------------------------------------------------------------

type noticeView struct {
	Text    string    `json:"text"`
	Created time.Time `json:"created"`
}

// noticeText says in words what an admin did.
func noticeText(kind, title string) string {
	switch kind {
	case store.NoticeDeleted:
		return "“" + title + "” was deleted by whoever runs this site, after somebody reported it."
	case store.NoticeBarred:
		return "The link to “" + title + "” was ended by whoever runs this site, after somebody reported it. You still have the song, but can't share it again."
	case store.NoticeLink:
		return "Whoever runs this site has made a link with which a new password can be chosen for your account. If you didn't ask them for it, get in touch with them."
	}
	return "" // from a newer version
}

func (s *Server) notices(ctx context.Context, user store.User) ([]noticeView, error) {
	list, err := s.store.Notices(ctx, user.ID)
	var views []noticeView
	for _, notice := range list {
		if text := noticeText(notice.Kind, notice.Title); text != "" {
			views = append(views, noticeView{text, notice.CreatedAt})
		}
	}
	return views, err
}

func (s *Server) deleteNotices(w http.ResponseWriter, r *http.Request, user store.User) {
	if err := s.store.ClearNotices(r.Context(), user.ID); err != nil {
		internal(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
