package backup

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/pcmerc/extractor-tractor/internal/engine"
	"github.com/pcmerc/extractor-tractor/internal/store"
)

var generous = store.Quota{Active: 100, Daily: 100, Stored: 100, Queue: 100, KeepFor: time.Hour}

type site struct {
	dir          string
	db           *store.Store
	user         store.User
	done, queued string
	session      string
}

func put(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func newSite(t *testing.T) *site {
	t.Helper()
	s := &site{dir: t.TempDir(), done: rand.Text(), queued: rand.Text()}
	db, err := store.Open(t.Context(), s.dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	s.db = db
	if s.user, err = db.CreateUser(t.Context(), "anna", "hash", ""); err != nil {
		t.Fatal(err)
	}
	if s.session, err = db.CreateSession(t.Context(), s.user.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateJob(t.Context(), s.done, s.user.ID, "Moonshine", "6stem", generous); err != nil {
		t.Fatal(err)
	}
	if _, err := db.NextJob(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := db.FinishJob(t.Context(), s.done, engine.Result{Seconds: 10, Stems: []engine.Stem{{Name: "vocals"}}}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateJob(t.Context(), s.queued, s.user.ID, "Waiting", "6stem", generous); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(s.dir, "secrets.key"), strings.Repeat("k", 32))
	put(t, filepath.Join(s.dir, "jobs", s.done, "vocals.flac"), "flac")
	put(t, filepath.Join(s.dir, "jobs", s.done, "guitar-middle.mp3"), "mp3")
	put(t, filepath.Join(s.dir, "jobs", s.done, "update", "vocals.flac"), "work in progress")
	put(t, filepath.Join(s.dir, "jobs", s.queued, "input"), "upload")
	put(t, filepath.Join(s.dir, "jobs", rand.Text(), "vocals.flac"), "of a deleted song")
	return s
}

func (s *site) backup(t *testing.T) []byte {
	t.Helper()
	var file bytes.Buffer
	if _, err := Write(t.Context(), s.dir, &file, "v1.2.3"); err != nil {
		t.Fatal(err)
	}
	if left, _ := filepath.Glob(filepath.Join(s.dir, temporary+"*")); len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}
	return file.Bytes()
}

// files returns what is in a folder, without the database.
func files(t *testing.T, dir string) map[string]string {
	t.Helper()
	found := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || strings.HasPrefix(entry.Name(), store.File) {
			return err
		}
		content, err := os.ReadFile(path)
		name, _ := filepath.Rel(dir, path)
		found[filepath.ToSlash(name)] = string(content)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func TestBackupAndRestore(t *testing.T) {
	s := newSite(t)
	file := s.backup(t) // while the site is running

	info, err := Check(t.Context(), bytes.NewReader(file))
	if err != nil || info.Program != "v1.2.3" || info.Files != 6 || time.Since(info.Created) > time.Minute {
		t.Errorf("got %+v, %v", info, err)
	}

	dir := filepath.Join(t.TempDir(), "new")
	info, err = Restore(t.Context(), bytes.NewReader(file), dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if info.Users != 1 || info.Songs != 2 || info.Left != 0 || info.Aside != "" {
		t.Errorf("got %+v", info)
	}
	want := map[string]string{
		"secrets.key":                           strings.Repeat("k", 32),
		"jobs/" + s.done + "/vocals.flac":       "flac",
		"jobs/" + s.done + "/guitar-middle.mp3": "mp3",
		"jobs/" + s.queued + "/input":           "upload",
	}
	if got := files(t, dir); !maps.Equal(got, want) {
		t.Errorf("got %v", got)
	}
	if runtime.GOOS != "windows" {
		filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
			if info, err := entry.Info(); err != nil || info.Mode().Perm()&0o077 != 0 {
				t.Errorf("others can read %s", path)
			}
			return nil
		})
	}

	db, err := store.Open(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if user, err := db.UserByName(t.Context(), "anna"); err != nil || user.Password != "hash" {
		t.Errorf("got %+v, %v", user, err)
	}
	if states, err := db.JobStates(t.Context()); err != nil || !maps.Equal(states, map[string]string{s.done: store.Done, s.queued: store.Queued}) {
		t.Errorf("got %v, %v", states, err)
	}
	if _, err := db.SessionUser(t.Context(), s.session); err == nil {
		t.Error("a backup must not keep anybody signed in")
	}
	if _, err := s.db.SessionUser(t.Context(), s.session); err != nil {
		t.Error("making a backup signed the user out:", err)
	}
}

func TestSongsThatGoMeanwhile(t *testing.T) {
	s := newSite(t)
	// The upload is deleted when the engine is done with it, after the copy was made.
	os.Remove(filepath.Join(s.dir, "jobs", s.queued, "input"))
	var file bytes.Buffer
	info, err := Write(t.Context(), s.dir, &file, "")
	if err != nil || info.Left != 1 || info.Songs != 1 {
		t.Fatalf("got %+v, %v", info, err)
	}
	// A song that its owner deletes while files are being read.
	file.Reset()
	deleted := false
	info, err = Write(t.Context(), s.dir, writerFunc(func(p []byte) (int, error) {
		if !deleted {
			deleted = true
			if err := s.db.DeleteJob(t.Context(), s.user.ID, s.done); err != nil {
				t.Error(err)
			}
		}
		return file.Write(p)
	}), "")
	if err != nil || info.Left != 2 || info.Songs != 0 {
		t.Fatalf("got %+v, %v", info, err)
	}
	if info, err := Restore(t.Context(), &file, t.TempDir(), false); err != nil || info.Songs != 0 || info.Users != 1 {
		t.Errorf("got %+v, %v", info, err)
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

func TestRestoreTakesThePlaceOfASite(t *testing.T) {
	file := newSite(t).backup(t)
	s := newSite(t)
	before := files(t, s.dir)

	if _, err := Restore(t.Context(), bytes.NewReader(file), s.dir, false); !errors.Is(err, ErrExists) {
		t.Errorf("got %v", err)
	}
	if _, err := Restore(t.Context(), bytes.NewReader(file), s.dir, true); !errors.Is(err, store.ErrInUse) {
		t.Errorf("got %v although the site is running", err)
	}
	if _, err := s.db.UserByName(t.Context(), "anna"); err != nil {
		t.Error("the running site stopped working:", err)
	}
	s.db.Close()
	if got := files(t, s.dir); !maps.Equal(got, before) {
		t.Error("a refused restore changed something")
	}

	info, err := Restore(t.Context(), bytes.NewReader(file), s.dir, true)
	if err != nil {
		t.Fatal(err)
	}
	if got := files(t, info.Aside); !maps.Equal(got, before) {
		t.Errorf("what was there before isn't aside: %v", got)
	}
	if got := files(t, filepath.Join(s.dir, "jobs")); len(got) != 3 || got[s.done+"/vocals.flac"] != "" {
		t.Errorf("got %v", got)
	}
	for _, dir := range []string{s.dir, info.Aside} { // both work
		db, err := store.Open(t.Context(), dir)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Check(t.Context()); err != nil {
			t.Error(err)
		}
		if _, err := db.UserByName(t.Context(), "anna"); err != nil {
			t.Error(err)
		}
		db.Close()
	}
}

// Whatever is wrong with a backup, the folder stays as it was.
func TestBadBackups(t *testing.T) {
	good := newSite(t).backup(t)
	s := newSite(t)
	s.db.Close()
	before := files(t, s.dir)
	entries := func(change func(*tar.Header, []byte) []byte) []byte {
		var out bytes.Buffer
		from, to := tar.NewReader(bytes.NewReader(good)), tar.NewWriter(&out)
		for {
			header, err := from.Next()
			if err != nil {
				break
			}
			content, _ := io.ReadAll(from)
			if content = change(header, content); content != nil {
				header.Size = int64(len(content))
				to.WriteHeader(header)
				to.Write(content)
			}
		}
		to.Close()
		return out.Bytes()
	}
	with := func(extra tar.Header, content string) []byte {
		added := false
		sum := ""
		return entries(func(header *tar.Header, old []byte) []byte {
			if header.Name == sumsName {
				return append(old, sum...)
			}
			if !added && header.Name == "secrets.key" {
				added = true
				sum = fmt.Sprintf("%x  %s\n", sha256.Sum256([]byte(content)), extra.Name)
				header.Name, header.Typeflag, header.Linkname = extra.Name, extra.Typeflag, extra.Linkname
				if extra.Typeflag != tar.TypeReg {
					return []byte{}
				}
				return []byte(content)
			}
			return old
		})
	}
	id := rand.Text()
	var sum string
	for name, file := range map[string][]byte{
		"empty":        nil,
		"another file": []byte("ID3" + strings.Repeat("music", 1000)),
		"cut off":      good[:len(good)/2],
		"cut off between two files": entries(func(header *tar.Header, content []byte) []byte {
			if header.Name == sumsName {
				return nil
			}
			return content
		}),
		"a changed song": entries(func(header *tar.Header, content []byte) []byte {
			if string(content) == "flac" {
				return []byte("evil")
			}
			return content
		}),
		"a missing song": entries(func(header *tar.Header, content []byte) []byte {
			if strings.HasSuffix(header.Name, ".mp3") {
				return nil
			}
			return content
		}),
		"no database": entries(func(header *tar.Header, content []byte) []byte {
			if header.Name == store.File {
				return nil
			}
			return content
		}),
		"a damaged database": entries(func(header *tar.Header, content []byte) []byte {
			switch header.Name {
			case store.File: // with the right checksum
				clear(content[len(content)/2:])
				sum = fmt.Sprintf("%x  %s\n", sha256.Sum256(content), store.File)
			case sumsName:
				lines := strings.SplitAfter(string(content), "\n")
				return []byte(strings.Join(lines[:len(lines)-2], "") + sum)
			}
			return content
		}),
		"a newer format": entries(func(header *tar.Header, content []byte) []byte {
			if header.Name == labelName {
				return bytes.Replace(content, []byte(`"format":1`), []byte(`"format":2`), 1)
			}
			return content
		}),
		"a way out":          with(tar.Header{Name: "../outside", Typeflag: tar.TypeReg}, "x"),
		"a way out of jobs":  with(tar.Header{Name: "jobs/" + id + "/../../../outside", Typeflag: tar.TypeReg}, "x"),
		"an absolute path":   with(tar.Header{Name: "/tmp/outside", Typeflag: tar.TypeReg}, "x"),
		"a link":             with(tar.Header{Name: "jobs/" + id + "/vocals.flac", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"}, ""),
		"a hidden file":      with(tar.Header{Name: "jobs/" + id + "/.htaccess", Typeflag: tar.TypeReg}, "x"),
		"something else":     with(tar.Header{Name: "extractor.db-wal", Typeflag: tar.TypeReg}, "x"),
		"the database twice": with(tar.Header{Name: store.File, Typeflag: tar.TypeReg}, "x"),
	} {
		t.Run(name, func(t *testing.T) {
			info, err := Restore(t.Context(), bytes.NewReader(file), s.dir, true)
			if err == nil {
				t.Fatalf("restored %+v", info)
			}
			t.Logf("%s: %v", name, err)
			if got := files(t, s.dir); !maps.Equal(got, before) {
				t.Errorf("something changed: %v", got)
			}
			if _, err := Check(t.Context(), bytes.NewReader(file)); err == nil && name != "a damaged database" {
				t.Error("the check found nothing")
			}
		})
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(s.dir), "outside")); err == nil {
		t.Error("a file got out")
	}
}

func TestRestoreGoesBackWhenItFails(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("renames don't fail in the same way")
	}
	file := newSite(t).backup(t)
	s := newSite(t)
	s.db.Close()
	before := files(t, s.dir)
	info, err := func() (Info, error) {
		defer func(old func(string, string) error) { rename = old }(rename)
		moved := 0
		rename = func(from, to string) error {
			if moved++; moved == 5 {
				return errors.New("the disk broke")
			}
			return os.Rename(from, to)
		}
		return Restore(t.Context(), bytes.NewReader(file), s.dir, true)
	}()
	if err == nil {
		t.Fatalf("got %+v", info)
	}
	if got := files(t, s.dir); !maps.Equal(got, before) {
		t.Errorf("got %v", got)
	}
	if left, _ := filepath.Glob(filepath.Join(s.dir, "*-*")); len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}
}

func TestStopping(t *testing.T) {
	s := newSite(t)
	ctx, cancel := context.WithCancel(t.Context())
	_, err := Write(ctx, s.dir, writerFunc(func(p []byte) (int, error) { cancel(); return len(p), nil }), "")
	if !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(s.dir, temporary+"*")); len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}
	if _, err := Write(t.Context(), t.TempDir(), io.Discard, ""); !errors.Is(err, ErrNoSite) {
		t.Errorf("got %v", err)
	}
}

func TestOldWorkIsRemoved(t *testing.T) {
	s := newSite(t)
	old, recent := filepath.Join(s.dir, temporary+"1"), filepath.Join(s.dir, temporary+"2")
	put(t, filepath.Join(old, store.File), "accounts")
	put(t, filepath.Join(recent, store.File), "accounts")
	past := time.Now().Add(-25 * time.Hour)
	os.Chtimes(old, past, past)
	if _, err := Write(t.Context(), s.dir, io.Discard, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); err == nil {
		t.Error("a copy of the database is left")
	}
	if _, err := os.Stat(recent); err != nil {
		t.Error("that one may still be at work")
	}
}
