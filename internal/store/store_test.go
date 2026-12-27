package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pcmerc/extractor-tractor/internal/auth"
	"github.com/pcmerc/extractor-tractor/internal/engine"
	"github.com/pcmerc/extractor-tractor/internal/music"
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
	token, _ := s.CreateToken(t.Context(), alice.ID, TokenReset, "", time.Hour)
	codes, _ := s.NewRecoveryCodes(t.Context(), alice.ID, false)
	secrets := append([]string{session, invite, link, token, auth.CleanCode(codes[0])}, codes...)
	files, _ := filepath.Glob(filepath.Join(dir, "*"))
	for _, path := range files {
		data, _ := os.ReadFile(path)
		for _, secret := range secrets {
			if strings.Contains(string(data), secret) {
				t.Errorf("%s contains a usable secret", path)
			}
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

func TestKeep(t *testing.T) {
	s, ctx := open(t), t.Context()
	alice, bob := addUser(t, s, "alice"), addUser(t, s, "bob")
	now := time.Now()
	s.now = func() time.Time { return now }
	for _, id := range []string{"a", "b", "c", "waiting"} {
		if _, err := s.CreateJob(ctx, id, alice.ID, id, "6stem", generous); err != nil {
			t.Fatal(err)
		}
		if id != "waiting" {
			s.NextJob(ctx)
			s.FinishJob(ctx, id, engine.Result{}, "")
		}
	}
	for id, user := range map[string]User{"waiting": alice, "nothing": alice, "a": bob} {
		if err := s.Keep(ctx, user.ID, id, 2); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s keeps %s: %v", user.Username, id, err)
		}
	}
	for _, id := range []string{"a", "b", "a"} {
		if err := s.Keep(ctx, alice.ID, id, 2); err != nil {
			t.Errorf("%s: %v", id, err)
		}
	}
	var quota *QuotaError
	if err := s.Keep(ctx, alice.ID, "c", 2); !errors.As(err, &quota) || quota.Limit != "kept" {
		t.Errorf("third song: %v", err)
	}
	s.StopKeeping(ctx, bob.ID, "a", time.Minute) // not theirs
	if job, _ := s.Job(ctx, alice.ID, "a"); !job.Kept {
		t.Error("bob ended the keeping of alice's song")
	}
	secret, _ := s.Share(ctx, alice.ID, "a")

	now = now.Add(2 * time.Hour)
	if expired, err := s.Expire(ctx); err != nil || len(expired) != 2 || slices.Contains(expired, "a") || slices.Contains(expired, "b") {
		t.Errorf("expired %v, %v", expired, err)
	}
	if _, err := s.SharedJob(ctx, secret); err != nil {
		t.Errorf("link to a kept song: %v", err)
	}
	// The time starts anew, and only for a song that was kept.
	for range 2 {
		if err := s.StopKeeping(ctx, alice.ID, "a", time.Hour); err != nil {
			t.Error(err)
		}
		if job, _ := s.Job(ctx, alice.ID, "a"); job.Kept || job.ExpiresAt.Unix() != now.Add(time.Hour).Unix() && job.ExpiresAt.Unix() != now.Add(30*time.Minute).Unix() {
			t.Errorf("got %+v", job)
		}
		now = now.Add(30 * time.Minute)
	}
	now = now.Add(time.Hour)
	if expired, _ := s.Expire(ctx); !slices.Equal(expired, []string{"a"}) {
		t.Errorf("expired %v", expired)
	}
}

func TestHarmony(t *testing.T) {
	s, ctx := open(t), t.Context()
	alice, bob := addUser(t, s, "alice"), addUser(t, s, "bob")
	s.CreateJob(ctx, "a", alice.ID, "a", "6stem", generous)
	corrected := &Harmony{&music.Key{Root: 9, Minor: true}, []music.Chord{{Start: 0, Root: 9, Kind: music.Min}}}
	if _, err := s.SaveHarmony(ctx, alice.ID, "a", 0, corrected); !errors.Is(err, ErrNotFound) {
		t.Errorf("unfinished song: %v", err)
	}
	s.NextJob(ctx)
	found := Harmony{&music.Key{Root: 0}, []music.Chord{{Start: 0, Root: 0, Kind: music.Maj}, {Start: 2, Root: 5, Kind: music.Maj}}}
	s.FinishJob(ctx, "a", engine.Result{Key: found.Key, Chords: found.Chords}, "")
	expect := func(what string, want Harmony, corrected bool, version int64) {
		t.Helper()
		jobs, err := s.Jobs(ctx, alice.ID)
		if err != nil || len(jobs) != 1 {
			t.Fatalf("%s: %v, %v", what, jobs, err)
		}
		if job := jobs[0]; !reflect.DeepEqual(job.Harmony, want) || job.Corrected != corrected || job.HarmonyVersion != version || !reflect.DeepEqual(job.Result.Chords, found.Chords) {
			t.Errorf("%s: got %+v", what, job)
		}
	}
	save := func(user User, version int64, harmony *Harmony, want error) {
		t.Helper()
		if _, err := s.SaveHarmony(ctx, user.ID, "a", version, harmony); !errors.Is(err, want) {
			t.Errorf("version %d: got %v, want %v", version, err, want)
		}
	}
	expect("new", found, false, 0)
	save(bob, 0, corrected, ErrNotFound)
	save(alice, 1, corrected, ErrChanged)
	save(alice, 0, corrected, nil)
	expect("corrected", *corrected, true, 1)
	save(alice, 0, &found, ErrChanged) // a page that is out of date
	save(alice, 1, nil, nil)
	expect("back to the estimate", found, false, 2)
	save(alice, 0, corrected, ErrChanged)
	save(alice, 2, corrected, nil)
	expect("corrected again", *corrected, true, 3)
	if err := s.DeleteJob(ctx, alice.ID, "a"); err != nil {
		t.Fatal(err)
	}
	var left int
	if s.db.QueryRow(`SELECT COUNT(*) FROM corrections`).Scan(&left); left != 0 {
		t.Error("corrections outlived their song")
	}
}

func TestSetlists(t *testing.T) {
	s, ctx := open(t), t.Context()
	alice, bob := addUser(t, s, "alice"), addUser(t, s, "bob")
	add := func(user User, id string) {
		t.Helper()
		if _, err := s.CreateJob(ctx, id, user.ID, "Song", "6stem", generous); err != nil {
			t.Fatal(err)
		}
		s.NextJob(ctx)
		if err := s.FinishJob(ctx, id, engine.Result{}, ""); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"a1", "a2", "a3"} {
		add(alice, id)
	}
	add(bob, "b1")
	if _, err := s.CreateJob(ctx, "waiting", alice.ID, "Song", "6stem", generous); err != nil {
		t.Fatal(err)
	}

	// Only the user's own finished songs get in, each once.
	gig, err := s.CreateSetlist(ctx, alice.ID, "gig", "Gig", []string{"a2", "b1", "a1", "waiting", "gone", "a2"}, 2)
	if err != nil || !slices.Equal(gig.Songs, []string{"a2", "a1"}) {
		t.Fatal(gig, err)
	}
	if _, err := s.CreateSetlist(ctx, alice.ID, "empty", "Empty", nil, 2); err != nil {
		t.Fatal(err)
	}
	var quota *QuotaError
	if _, err := s.CreateSetlist(ctx, alice.ID, "more", "More", nil, 2); !errors.As(err, &quota) || quota.Limit != "setlists" {
		t.Errorf("one too many: %v", err)
	}
	saved, err := s.SaveSetlist(ctx, alice.ID, "gig", gig.Version, "Friday", []string{"a3", "a1", "a2"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveSetlist(ctx, alice.ID, "gig", gig.Version, "Old", nil); !errors.Is(err, ErrChanged) {
		t.Errorf("change of an old version: %v", err)
	}
	if _, err := s.SaveSetlist(ctx, bob.ID, "gig", saved.Version, "Mine", nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("someone else's setlist: %v", err)
	}
	if err := s.DeleteSetlist(ctx, bob.ID, "gig"); !errors.Is(err, ErrNotFound) {
		t.Errorf("delete someone else's setlist: %v", err)
	}
	if lists, _ := s.Setlists(ctx, bob.ID); len(lists) != 0 {
		t.Errorf("bob sees %v", lists)
	}

	// A deleted song leaves the setlist, a deleted setlist leaves the songs.
	s.DeleteJob(ctx, alice.ID, "a1")
	want := []Setlist{{"gig", "Friday", []string{"a3", "a2"}, 2}, {"empty", "Empty", []string{}, 1}}
	slices.SortFunc(want, func(a, b Setlist) int { return strings.Compare(a.ID, b.ID) })
	lists, err := s.Setlists(ctx, alice.ID)
	slices.SortFunc(lists, func(a, b Setlist) int { return strings.Compare(a.ID, b.ID) })
	if err != nil || !reflect.DeepEqual(lists, want) {
		t.Errorf("got %v, %v", lists, err)
	}
	if err := s.DeleteSetlist(ctx, alice.ID, "gig"); err != nil {
		t.Error(err)
	}
	if jobs, _ := s.Jobs(ctx, alice.ID); len(jobs) != 3 {
		t.Errorf("%d songs left, want 3", len(jobs))
	}
	if _, err := s.DeleteUser(ctx, alice.ID); err != nil {
		t.Error(err)
	}
	if lists, _ := s.Setlists(ctx, alice.ID); len(lists) != 0 {
		t.Error("setlists outlived their user")
	}
}

func TestRename(t *testing.T) {
	s, ctx := open(t), t.Context()
	alice, bob := addUser(t, s, "alice"), addUser(t, s, "bob")
	s.CreateJob(ctx, "a1", alice.ID, "track01", "6stem", generous)
	if err := s.RenameJob(ctx, bob.ID, "a1", "Mine"); !errors.Is(err, ErrNotFound) {
		t.Errorf("someone else's song: %v", err)
	}
	if err := s.RenameJob(ctx, alice.ID, "a1", "Blue Moon"); err != nil {
		t.Error(err)
	}
	if job, _ := s.Job(ctx, alice.ID, "a1"); job.Title != "Blue Moon" {
		t.Errorf("title is %q", job.Title)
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

func TestLeads(t *testing.T) {
	s, ctx := open(t), t.Context()
	alice, bob := addUser(t, s, "alice"), addUser(t, s, "bob")
	quota := Quota{Active: 5, Stored: 5, Daily: 5, Queue: 5, KeepFor: time.Hour}
	s.CreateJob(ctx, "song", alice.ID, "Song", "6stem", quota)
	if _, err := s.StartLead(ctx, alice.ID, "song"); !errors.Is(err, ErrTaken) {
		t.Errorf("unfinished song: %v", err)
	}
	s.NextJob(ctx)
	s.FinishJob(ctx, "song", engine.Result{}, "")
	state := func() string {
		job, err := s.Job(ctx, alice.ID, "song")
		if err != nil {
			t.Fatal(err)
		}
		return job.Lead.State + " " + job.Lead.Error
	}
	if _, err := s.StartLead(ctx, bob.ID, "song"); !errors.Is(err, ErrNotFound) || state() != " " {
		t.Errorf("bob: %v, %q", err, state())
	}
	if remote, err := s.StartLead(ctx, alice.ID, "song"); err != nil || remote != "" || state() != "running " {
		t.Errorf("start: %q, %v, %q", remote, err, state())
	}
	if _, err := s.StartLead(ctx, alice.ID, "song"); !errors.Is(err, ErrTaken) {
		t.Errorf("twice at once: %v", err)
	}
	s.SetLeadRemote(ctx, "song", "job-1")
	if err := s.InterruptLeads(ctx, "interrupted"); err != nil || state() != "failed interrupted" {
		t.Errorf("restart: %v, %q", err, state())
	}
	if remote, err := s.StartLead(ctx, alice.ID, "song"); err != nil || remote != "job-1" || state() != "running " {
		t.Errorf("again: %q, %v, %q", remote, err, state())
	}
	if err := s.FinishLead(ctx, "song", ""); err != nil || state() != "done " {
		t.Errorf("finish: %v, %q", err, state())
	}
	if _, err := s.StartLead(ctx, alice.ID, "song"); !errors.Is(err, ErrTaken) {
		t.Errorf("once more: %v", err)
	}
	s.DeleteJob(ctx, alice.ID, "song")
	if err := s.FinishLead(ctx, "song", ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("deleted song: %v", err)
	}
}

func TestUpdates(t *testing.T) {
	s, ctx := open(t), t.Context()
	now := time.Now()
	s.now = func() time.Time { return now }
	alice, bob := addUser(t, s, "alice"), addUser(t, s, "bob")
	add := func(user User, id string) {
		t.Helper()
		if _, err := s.CreateJob(ctx, id, user.ID, id, "6stem", generous); err != nil {
			t.Fatal(err)
		}
	}
	finish := func(id string) {
		t.Helper()
		s.NextJob(ctx)
		if err := s.FinishJob(ctx, id, engine.Result{Seconds: 10}, ""); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"a1", "a2", "a3"} {
		add(alice, id)
		finish(id)
	}
	add(bob, "b1")
	if err := s.StartUpdate(ctx, bob.ID, "b1", 9); !errors.Is(err, ErrNotFound) {
		t.Errorf("not separated yet: %v", err)
	}
	finish("b1")
	if err := s.StartUpdate(ctx, bob.ID, "a1", 9); !errors.Is(err, ErrNotFound) {
		t.Errorf("someone else's: %v", err)
	}
	for _, id := range []string{"a1", "a2", "a3"} {
		if err := s.StartUpdate(ctx, alice.ID, id, 4); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.StartUpdate(ctx, alice.ID, "a1", 4); !errors.Is(err, ErrTaken) {
		t.Errorf("twice: %v", err)
	}
	now = now.Add(10 * time.Second)
	s.StartUpdate(ctx, bob.ID, "b1", 9)

	// Bob has to wait for one song only, not for all three.
	next := func(want string) {
		t.Helper()
		job, err := s.NextUpdate(ctx)
		if err != nil || job.ID != want || job.Update.State != Running || job.State != Done {
			t.Fatalf("got %+v, %v; want %s", job, err, want)
		}
	}
	next("a1")
	next("b1")
	next("a2")
	if err := s.FinishUpdate(ctx, "a1", engine.Result{Seconds: 10, Analysis: 1}, ""); err != nil {
		t.Error(err)
	}
	if job, _ := s.Job(ctx, alice.ID, "a1"); job.Result.Analysis != 1 || job.Update.State != "" || job.State != Done {
		t.Errorf("got %+v", job)
	}
	s.FinishUpdate(ctx, "b1", engine.Result{}, "timeout")
	if job, _ := s.Job(ctx, bob.ID, "b1"); job.Update != (Update{Failed, "timeout"}) || job.Result.Seconds != 10 {
		t.Errorf("got %+v", job)
	}

	// A restart: what was interrupted goes on once, and what failed may be tried again.
	if err := s.RequeueAll(ctx); err != nil {
		t.Fatal(err)
	}
	next("a2")
	if job, _ := s.Job(ctx, bob.ID, "b1"); job.Update.State != "" {
		t.Errorf("still failed: %+v", job)
	}
	s.RequeueUpdate(ctx, "a2")
	if job, _ := s.Job(ctx, alice.ID, "a2"); job.Update != (Update{Failed, "failed"}) {
		t.Errorf("after two attempts: %+v", job)
	}
	if err := s.StartUpdate(ctx, alice.ID, "a2", 4); err != nil {
		t.Errorf("another try: %v", err)
	}
	var quota *QuotaError
	if err := s.StartUpdate(ctx, alice.ID, "a1", 4); !errors.As(err, &quota) {
		t.Errorf("more than allowed: %v", err)
	}
	s.DeleteJob(ctx, alice.ID, "a3")
	if err := s.FinishUpdate(ctx, "a3", engine.Result{}, ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("deleted meanwhile: %v", err)
	}
}
