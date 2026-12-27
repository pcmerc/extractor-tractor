package store

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/pcmerc/extractor-tractor/internal/engine"
)

// addSong adds a finished song.
func addSong(t *testing.T, s *Store, user User, id string) {
	t.Helper()
	_, err1 := s.CreateJob(t.Context(), id, user.ID, "Song "+id, "4stem", generous)
	_, err2 := s.NextJob(t.Context())
	err3 := s.FinishJob(t.Context(), id, engine.Result{Seconds: 60}, "")
	if err := errors.Join(err1, err2, err3); err != nil {
		t.Fatal(err)
	}
}

func TestAccounts(t *testing.T) {
	s, ctx := open(t), t.Context()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	for _, name := range []string{"bob", "Alice", "a_b", "axb", "carol"} {
		addUser(t, s, name)
	}
	alice, _ := s.UserByName(ctx, "alice")
	addSong(t, s, alice, "one")
	addSong(t, s, alice, "two")
	s.SetAuthenticator(ctx, alice.ID, []byte("x"), 1)
	session, _ := s.CreateSession(ctx, alice.ID)
	names := func(search, after string, limit int) (names []string) {
		accounts, err := s.Accounts(ctx, search, after, limit)
		if err != nil {
			t.Fatal(err)
		}
		for _, account := range accounts {
			names = append(names, account.Username)
		}
		return names
	}
	for _, test := range []struct {
		search, after string
		limit         int
		want          []string
	}{
		{"", "", 10, []string{"a_b", "Alice", "axb", "bob", "carol"}},
		{"", "ALICE", 2, []string{"axb", "bob"}},
		{"A_B", "", 10, []string{"a_b"}},
		{"%", "", 10, nil},
		{"li", "", 10, []string{"Alice"}},
	} {
		if got := names(test.search, test.after, test.limit); !slices.Equal(got, test.want) {
			t.Errorf("%+v: got %v", test, got)
		}
	}

	now = now.Add(50 * time.Hour)
	if _, err := s.SessionUser(ctx, session); err != nil {
		t.Fatal(err)
	}
	s.DeleteSession(ctx, session)
	s.SetAdmin(ctx, alice.ID, true)
	accounts, _ := s.Accounts(ctx, "alice", "", 1)
	slices.Sort(accounts[0].Jobs)
	if got := accounts[0]; !got.Admin || !got.SecondStep || got.Email || !slices.Equal(got.Jobs, []string{"one", "two"}) || !got.Seen.Equal(time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("got %+v", got)
	}
	if accounts, _ := s.Accounts(ctx, "bob", "", 1); !accounts[0].Seen.IsZero() || accounts[0].Jobs != nil || accounts[0].Admin {
		t.Errorf("got %+v", accounts[0])
	}

	if admins, err := s.Admins(ctx); err != nil || len(admins) != 1 || admins[0].ID != alice.ID {
		t.Errorf("got %v, %v", admins, err)
	}
	s.SetAdmin(ctx, alice.ID, true)
	s.SetAdmin(ctx, alice.ID, false)
	if admin, err := s.IsAdmin(ctx, alice.ID); err != nil || admin {
		t.Errorf("got %v, %v", admin, err)
	}
	if totals, err := s.Totals(ctx); err != nil || totals != (Totals{Users: 5, Songs: 2}) {
		t.Errorf("got %+v, %v", totals, err)
	}
}

func TestReports(t *testing.T) {
	s, ctx := open(t), t.Context()
	alice, bob := addUser(t, s, "alice"), addUser(t, s, "bob")
	for _, id := range []string{"one", "two", "three"} {
		addSong(t, s, alice, id)
	}
	link, _ := s.Share(ctx, alice.ID, "one")
	report := func(id string, by int64, text string) int {
		t.Helper()
		number, err := s.AddReport(ctx, id, by, Report{Reason: "other", Text: text})
		if err != nil {
			t.Fatal(err)
		}
		return number
	}
	if _, err := s.ReportedSong(ctx, "one"); !errors.Is(err, ErrNotFound) {
		t.Errorf("before any report: %v", err)
	}
	report("two", 0, "first")
	report("one", bob.ID, "old")
	if n := report("one", bob.ID, "new"); n != 1 {
		t.Errorf("bob reported it again: got %d", n)
	}
	if n := report("one", 0, "stranger"); n != 2 {
		t.Errorf("got %d", n)
	}
	if _, err := s.AddReport(ctx, "missing", 0, Report{}); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing song: %v", err)
	}
	songs, err := s.ReportedSongs(ctx, 10)
	if err != nil || len(songs) != 2 || songs[0].ID != "two" || songs[1].Owner.Username != "alice" || !songs[1].Shared {
		t.Fatalf("got %+v, %v", songs, err)
	}
	if got := songs[1].Reports; len(got) != 2 || got[0].Reporter != "bob" || got[0].Text != "new" || got[1].Reporter != "" {
		t.Errorf("got %+v", got)
	}

	// Nothing can be done to a song that nobody reported.
	for name, do := range map[string]func() error{
		"dismiss": func() error { return s.DismissReports(ctx, "three") },
		"bar":     func() error { return s.BarReported(ctx, "three") },
		"delete":  func() error { return s.DeleteReported(ctx, "three") },
	} {
		if err := do(); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := s.BarReported(ctx, "one"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SharedJob(ctx, link); !errors.Is(err, ErrNotFound) {
		t.Errorf("the link still works: %v", err)
	}
	if _, err := s.Share(ctx, alice.ID, "one"); !errors.Is(err, ErrBarred) {
		t.Errorf("shared again: %v", err)
	}
	if _, err := s.ReportedSong(ctx, "one"); !errors.Is(err, ErrNotFound) {
		t.Errorf("the report is still open: %v", err)
	}
	if err := s.DeleteReported(ctx, "two"); err != nil {
		t.Fatal(err)
	}
	if n, err := s.Reported(ctx); err != nil || n != 0 {
		t.Errorf("%d songs left, %v", n, err)
	}
	if jobs, _ := s.Jobs(ctx, alice.ID); len(jobs) != 2 {
		t.Errorf("%d songs", len(jobs))
	}
	s.AddNotice(ctx, alice.ID, NoticeLink)
	notices, err := s.Notices(ctx, alice.ID)
	if err != nil || len(notices) != 3 || notices[0].Kind != NoticeLink || notices[1].Kind != NoticeDeleted || notices[1].Title != "Song two" || notices[2].Kind != NoticeBarred {
		t.Errorf("got %+v, %v", notices, err)
	}
	s.ClearNotices(ctx, bob.ID)
	if notices, _ := s.Notices(ctx, alice.ID); len(notices) != 3 {
		t.Error("bob put away what was for alice")
	}
	s.ClearNotices(ctx, alice.ID)
	if notices, _ := s.Notices(ctx, alice.ID); notices != nil {
		t.Errorf("got %+v", notices)
	}

	for i := range maxReportsSong + 1 {
		if _, err := s.AddReport(ctx, "three", 0, Report{Text: fmt.Sprint(i)}); errors.Is(err, ErrQuota) != (i == maxReportsSong) {
			t.Errorf("report %d: %v", i+1, err)
		}
	}
	if err := s.DismissReports(ctx, "three"); err != nil {
		t.Error(err)
	}
	if _, err := s.Share(ctx, alice.ID, "three"); err != nil {
		t.Errorf("after dismissing: %v", err)
	}
}

func TestInviteList(t *testing.T) {
	s, ctx := open(t), t.Context()
	s.CreateInvite(ctx, "expired", -time.Hour)
	used, _ := s.CreateInvite(ctx, "used", time.Hour)
	s.CreateUser(ctx, "alice", "x", used)
	code, _ := s.CreateInvite(ctx, "new", time.Hour)
	invites, err := s.Invites(ctx)
	if err != nil || len(invites) != 2 || invites[0].Note != "new" || !invites[0].UsedAt.IsZero() || invites[1].UsedBy != "alice" || invites[1].UsedAt.IsZero() {
		t.Fatalf("got %+v, %v", invites, err)
	}
	if ok, _ := s.InviteValid(ctx, invites[0].ID); ok {
		t.Error("the ID of an invite works as its code")
	}
	for _, id := range []string{invites[1].ID, "zz", "", "00"} {
		if err := s.DeleteInvite(ctx, id); !errors.Is(err, ErrNotFound) {
			t.Errorf("%q: %v", id, err)
		}
	}
	if err := s.DeleteInvite(ctx, invites[0].ID); err != nil {
		t.Error(err)
	}
	if ok, _ := s.InviteValid(ctx, code); ok {
		t.Error("a deleted invite works")
	}
}
