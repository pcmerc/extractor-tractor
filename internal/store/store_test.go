package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pcmerc/extractor-tractor/internal/engine"
)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func addUser(t *testing.T, s *Store, name string) User {
	t.Helper()
	user, err := s.CreateUser(t.Context(), name, "hash", "")
	if err != nil {
		t.Fatal(err)
	}
	return user
}

var generous = Quota{Active: 100, Stored: 100, Daily: 100, Queue: 100, KeepFor: time.Hour}

func TestUsersAndInvites(t *testing.T) {
	s, ctx := open(t), t.Context()
	addUser(t, s, "Alice")
	if _, err := s.CreateUser(ctx, "alice", "x", ""); !errors.Is(err, ErrTaken) {
		t.Errorf("same name in other case: %v", err)
	}
	code, _ := s.CreateInvite(ctx, "for bob", time.Hour)
	if ok, _ := s.InviteValid(ctx, code); !ok {
		t.Error("fresh invite is invalid")
	}

	// Only one of many simultaneous attempts may win.
	var wins sync.Map
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			if user, err := s.CreateUser(ctx, fmt.Sprintf("bob%d", i), "x", code); err == nil {
				wins.Store(user.Username, true)
			} else if !errors.Is(err, ErrInvite) {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	count := 0
	wins.Range(func(any, any) bool { count++; return true })
	if users, _ := s.Users(ctx); count != 1 || len(users) != 2 {
		t.Errorf("invite used %d times, %d users", count, len(users))
	}

	expired, _ := s.CreateInvite(ctx, "", -time.Minute)
	if _, err := s.CreateUser(ctx, "carol", "x", expired); !errors.Is(err, ErrInvite) {
		t.Errorf("expired invite: %v", err)
	}
	if _, err := s.UserByName(ctx, "carol"); !errors.Is(err, ErrNotFound) {
		t.Error("account was created despite the bad invite")
	}
}

func TestSessions(t *testing.T) {
	s, ctx := open(t), t.Context()
	alice := addUser(t, s, "alice")
	now := time.Now()
	s.now = func() time.Time { return now }

	secret, _ := s.CreateSession(ctx, alice.ID)
	other, _ := s.CreateSession(ctx, alice.ID)
	if user, err := s.SessionUser(ctx, secret); err != nil || user.ID != alice.ID {
		t.Fatal(user, err)
	}
	if _, err := s.SessionUser(ctx, "guess"); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}

	// A new password ends the other sessions.
	s.SetPassword(ctx, alice.ID, "new", secret)
	if _, err := s.SessionUser(ctx, other); !errors.Is(err, ErrNotFound) {
		t.Error("other session survived a password change")
	}
	// Regular use keeps a session alive, up to the overall limit.
	for range 9 {
		now = now.Add(3 * 24 * time.Hour)
		if _, err := s.SessionUser(ctx, secret); err != nil {
			t.Fatal(err)
		}
	}
	now = now.Add(4 * 24 * time.Hour)
	if _, err := s.SessionUser(ctx, secret); !errors.Is(err, ErrNotFound) {
		t.Error("session outlived its maximum")
	}
	idle, _ := s.CreateSession(ctx, alice.ID)
	now = now.Add(SessionIdle + time.Hour)
	if _, err := s.SessionUser(ctx, idle); !errors.Is(err, ErrNotFound) {
		t.Error("idle session survived")
	}

	secret, _ = s.CreateSession(ctx, alice.ID)
	s.SetDisabled(ctx, alice.ID, true)
	s.SetDisabled(ctx, alice.ID, false)
	if _, err := s.SessionUser(ctx, secret); !errors.Is(err, ErrNotFound) {
		t.Error("session survived a block")
	}
}

func TestSecretsAreNotStored(t *testing.T) {
	dir := t.TempDir()
	s, _ := Open(t.Context(), dir)
	defer s.Close()
	alice := addUser(t, s, "alice")
	session, _ := s.CreateSession(t.Context(), alice.ID)
	invite, _ := s.CreateInvite(t.Context(), "", time.Hour)
	s.CreateJob(t.Context(), "a1", alice.ID, "Song", "6stem", generous)
	s.NextJob(t.Context())
	s.FinishJob(t.Context(), "a1", engine.Result{}, "")
	link, err := s.Share(t.Context(), alice.ID, "a1")
	if err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*"))
	for _, path := range files {
		data, _ := os.ReadFile(path)
		if strings.Contains(string(data), session) || strings.Contains(string(data), invite) || strings.Contains(string(data), link) {
			t.Errorf("%s contains a usable secret", path)
		}
		if info, _ := os.Stat(path); info.Mode().Perm()&0o077 != 0 {
			t.Errorf("%s has mode %v", path, info.Mode())
		}
	}
}

func TestPractice(t *testing.T) {
	s, ctx := open(t), t.Context()
	alice, bob := addUser(t, s, "alice"), addUser(t, s, "bob")
	s.CreateJob(ctx, "a1", alice.ID, "Song", "6stem", generous)
	if err := s.SavePractice(ctx, alice.ID, "a1", "p1", ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("saving for an unfinished song: %v", err)
	}
	s.NextJob(ctx)
	s.FinishJob(ctx, "a1", engine.Result{}, "")
	expect := func(user int64, player, sections string) {
		t.Helper()
		if gotPlayer, gotSections, err := s.Practice(ctx, user, "a1"); gotPlayer != player || gotSections != sections || err != nil {
			t.Errorf("got %q, %q, %v; want %q, %q", gotPlayer, gotSections, err, player, sections)
		}
	}
	save := func(player, sections string) {
		t.Helper()
		if err := s.SavePractice(ctx, alice.ID, "a1", player, sections); err != nil {
			t.Fatal(err)
		}
	}
	expect(alice.ID, "", "")
	save("p1", "")
	save("", "s1")
	expect(alice.ID, "p1", "s1")
	save("p2", "")
	expect(alice.ID, "p2", "s1")
	expect(bob.ID, "", "")
	if err := s.SavePractice(ctx, bob.ID, "a1", "evil", "evil"); !errors.Is(err, ErrNotFound) {
		t.Errorf("bob can change alice's settings: %v", err)
	}
	expect(alice.ID, "p2", "s1")
	if err := s.DeleteJob(ctx, alice.ID, "a1"); err != nil {
		t.Fatal(err)
	}
	var left int
	if s.db.QueryRow(`SELECT COUNT(*) FROM practice`).Scan(&left); left != 0 {
		t.Error("settings outlived their song")
	}
}

func TestJobsBelongToTheirUser(t *testing.T) {
	s, ctx := open(t), t.Context()
	alice, bob := addUser(t, s, "alice"), addUser(t, s, "bob")
	if _, err := s.CreateJob(ctx, "a1", alice.ID, "Song", "6stem", generous); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Job(ctx, bob.ID, "a1"); !errors.Is(err, ErrNotFound) {
		t.Error("bob can see alice's job")
	}
	if err := s.DeleteJob(ctx, bob.ID, "a1"); !errors.Is(err, ErrNotFound) {
		t.Error("bob can delete alice's job")
	}
	if jobs, _ := s.Jobs(ctx, bob.ID); len(jobs) != 0 {
		t.Error("bob's list has alice's job")
	}
	if jobs, err := s.DeleteUser(ctx, alice.ID); err != nil || len(jobs) != 1 {
		t.Error(jobs, err)
	}
	if left, _ := s.JobIDs(ctx); len(left) != 0 {
		t.Error("jobs outlived their user")
	}
}

func TestQueue(t *testing.T) {
	s, ctx := open(t), t.Context()
	alice, bob := addUser(t, s, "alice"), addUser(t, s, "bob")
	now := time.Now()
	s.now = func() time.Time { now = now.Add(time.Second); return now }
	for _, id := range []string{"a1", "a2", "a3"} {
		s.CreateJob(ctx, id, alice.ID, id, "6stem", generous)
	}
	s.CreateJob(ctx, "b1", bob.ID, "b1", "6stem", generous)

	var order []string
	for range 4 {
		job, err := s.NextJob(ctx)
		if err != nil {
			t.Fatal(err)
		}
		order = append(order, job.ID)
	}
	if got := strings.Join(order, " "); got != "a1 b1 a2 a3" {
		t.Errorf("order %q does not take turns", got)
	}
	if _, err := s.NextJob(ctx); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}

	want := engine.Result{Seconds: 3, BPM: 120, Stems: []engine.Stem{{Name: "bass", LevelDB: -3}}}
	if err := s.FinishJob(ctx, "a1", want, ""); err != nil {
		t.Fatal(err)
	}
	if job, _ := s.Job(ctx, alice.ID, "a1"); job.State != Done || job.Result.BPM != 120 || len(job.Result.Stems) != 1 {
		t.Errorf("got %+v", job)
	}
	s.FinishJob(ctx, "a2", engine.Result{}, engine.CodeNoAudio)
	if job, _ := s.Job(ctx, alice.ID, "a2"); job.State != Failed || job.Error != engine.CodeNoAudio {
		t.Errorf("got %+v", job)
	}

	// Interrupted jobs get one more try.
	s.RequeueAll(ctx)
	if job, _ := s.Job(ctx, alice.ID, "a3"); job.State != Queued {
		t.Errorf("got %+v", job)
	}
	s.NextJob(ctx)
	s.NextJob(ctx)
	s.RequeueAll(ctx)
	if job, _ := s.Job(ctx, alice.ID, "a3"); job.State != Failed {
		t.Errorf("got %+v", job)
	}
}

func TestQuota(t *testing.T) {
	s, ctx := open(t), t.Context()
	alice, bob := addUser(t, s, "alice"), addUser(t, s, "bob")
	now := time.Now()
	s.now = func() time.Time { return now }
	limit := func(err error) string {
		var quota *QuotaError
		if errors.As(err, &quota) {
			return quota.Limit
		}
		return fmt.Sprint(err)
	}
	quota := Quota{Active: 2, Stored: 3, Daily: 4, Queue: 3, KeepFor: time.Hour}
	add := func(user User, id string) error {
		_, err := s.CreateJob(ctx, id, user.ID, id, "6stem", quota)
		return err
	}
	finish := func() {
		for {
			job, err := s.NextJob(ctx)
			if err != nil {
				return
			}
			s.FinishJob(ctx, job.ID, engine.Result{}, "")
		}
	}

	add(alice, "1")
	add(alice, "2")
	if got := limit(add(alice, "3")); got != "active" {
		t.Error(got)
	}
	add(bob, "4")
	if got := limit(add(bob, "5")); got != "queue" {
		t.Error(got)
	}
	finish()
	add(alice, "3")
	finish()
	if got := limit(add(alice, "6")); got != "stored" {
		t.Error(got)
	}
	// Deleting frees storage but not the daily allowance.
	s.DeleteJob(ctx, alice.ID, "1")
	s.DeleteJob(ctx, alice.ID, "2")
	if err := add(alice, "6"); err != nil {
		t.Error(err)
	}
	finish()
	if got := limit(add(alice, "7")); got != "daily" {
		t.Error(got)
	}
	now = now.Add(24 * time.Hour)
	if err := add(alice, "7"); err != nil {
		t.Error(err)
	}
	if expired, err := s.Expire(ctx); err != nil || len(expired) != 3 {
		t.Errorf("expired %v, %v", expired, err)
	}

	for range 2 {
		if err := s.Use(ctx, bob.ID, "coach", 2); err != nil {
			t.Error(err)
		}
	}
	if got := limit(s.Use(ctx, bob.ID, "coach", 2)); got != "daily" {
		t.Error(got)
	}
}
