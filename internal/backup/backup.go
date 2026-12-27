// Package backup saves everything that the web application keeps in one file, while it
// runs, and puts it back.
//
// The file is a tar archive, so that its contents can also be reached without this
// program: the songs, the database and the keys. The first entry says what it is, and the
// last one has a checksum of every other, which shows whether anything is missing.
package backup

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/pcmerc/extractor-tractor/internal/store"
)

const (
	labelName = "extractor-tractor-backup.json"
	sumsName  = "SHA256SUMS"
	format    = 1
	maxText   = 64 << 20 // of the label and the checksums
	temporary = "backup-tmp-"
)

// The web application makes these when it needs them.
var keyFiles = []string{"secrets.key", "cookie.key"}

var (
	songFile = regexp.MustCompile(`^jobs/([A-Z2-7]{26})/([a-z][a-z0-9-]{0,40}(?:\.[a-z0-9]{1,5})?)$`)
	sumLine  = regexp.MustCompile(`^([0-9a-f]{64})  (\S+)$`)
)

// ErrExists means that there is a site already where one is to be restored.
var ErrExists = errors.New("there is a site in this folder already")

// ErrNoSite means that there is nothing to back up.
var ErrNoSite = errors.New("there is no site in this folder")

type label struct {
	Format  int       `json:"format"`
	Program string    `json:"program"`
	Created time.Time `json:"created"`
}

// Info is what a backup holds.
type Info struct {
	Created      time.Time
	Program      string // the version that made it
	Users, Songs int    // not known from Check
	Files        int
	Bytes        int64
	// Left counts songs that aren't in the backup because they were deleted or
	// finished while it was made.
	Left int
	// Aside is the folder with what was there before, if there was anything.
	Aside string
}

// --- Making one ----------------------------------------------------------

type writer struct {
	tar  *tar.Writer
	sums bytes.Buffer
	now  time.Time
	info Info
}

func (w *writer) add(ctx context.Context, name string, size int64, modified time.Time, from io.Reader) error {
	if err := w.tar.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: 0o600, Size: size, ModTime: modified, Format: tar.FormatPAX}); err != nil {
		return err
	}
	sum := sha256.New()
	if _, err := io.CopyN(io.MultiWriter(w.tar, sum), reader{ctx, from}, size); err != nil {
		if errors.Is(err, io.EOF) {
			err = fmt.Errorf("%s got shorter while it was read", name)
		}
		return err
	}
	if name != sumsName {
		fmt.Fprintf(&w.sums, "%x  %s\n", sum.Sum(nil), name)
		w.info.Files++
		w.info.Bytes += size
	}
	return nil
}

func (w *writer) text(ctx context.Context, name string, content []byte) error {
	return w.add(ctx, name, int64(len(content)), w.now, bytes.NewReader(content))
}

func (w *writer) file(ctx context.Context, name, path string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	return w.add(ctx, name, info.Size(), info.ModTime(), file)
}

// Write writes a backup of the web application's data in dir. The application can go on
// running.
func Write(ctx context.Context, dir string, to io.Writer, program string) (Info, error) {
	if _, err := os.Stat(filepath.Join(dir, store.File)); errors.Is(err, os.ErrNotExist) {
		return Info{}, ErrNoSite
	}
	work, err := workFolder(dir)
	if err != nil {
		return Info{}, err
	}
	defer os.RemoveAll(work)

	live, err := store.Open(ctx, dir)
	if err != nil {
		return Info{}, err
	}
	defer live.Close()
	if err := live.CopyTo(ctx, work); err != nil {
		return Info{}, fmt.Errorf("copy the database: %w", err)
	}
	snapshot, err := store.Open(ctx, work)
	if err != nil {
		return Info{}, err
	}
	defer snapshot.Close()
	// Whoever gets hold of the file must not be signed in with it. And who has signed out
	// since must not be signed in again when it is restored.
	if err := snapshot.ForgetSessions(ctx); err != nil {
		return Info{}, err
	}

	w := &writer{tar: tar.NewWriter(to), now: time.Now().UTC().Truncate(time.Second)}
	w.info.Created, w.info.Program = w.now, program
	about, err := json.Marshal(label{format, program, w.now})
	if err != nil {
		return Info{}, err
	}
	if err := w.text(ctx, labelName, append(about, '\n')); err != nil {
		return Info{}, err
	}
	if err := w.songs(ctx, dir, live, snapshot); err != nil {
		return Info{}, err
	}
	for _, name := range keyFiles {
		if err := w.file(ctx, name, filepath.Join(dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return Info{}, err
		}
	}
	totals, err := snapshot.Totals(ctx)
	if err != nil {
		return Info{}, err
	}
	w.info.Users, w.info.Songs = totals.Users, totals.Songs
	if err := snapshot.Close(); err != nil { // puts everything into the file
		return Info{}, err
	}
	if err := w.file(ctx, store.File, filepath.Join(work, store.File)); err != nil {
		return Info{}, err
	}
	if err := w.text(ctx, sumsName, w.sums.Bytes()); err != nil {
		return Info{}, err
	}
	return w.info, w.tar.Close()
}

// songs adds the files of all songs in the snapshot. Songs that change meanwhile leave the
// snapshot, so that it never mentions a song whose files are missing.
func (w *writer) songs(ctx context.Context, dir string, live, snapshot *store.Store) error {
	states, err := snapshot.JobStates(ctx)
	if err != nil {
		return err
	}
	drop := func(id string) error {
		w.info.Left++
		return snapshot.DropJob(ctx, id)
	}
	// The uploads that wait for the engine first: they are deleted once it is done.
	var done []string
	for id, state := range states {
		if state != store.Queued && state != store.Running {
			done = append(done, id)
			continue
		}
		switch err := w.file(ctx, "jobs/"+id+"/input", filepath.Join(dir, "jobs", id, "input")); {
		case errors.Is(err, os.ErrNotExist):
			if err := drop(id); err != nil {
				return err
			}
		case err != nil:
			return err
		}
	}
	slices.Sort(done)
	for _, id := range done {
		entries, err := os.ReadDir(filepath.Join(dir, "jobs", id))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		for _, entry := range entries {
			name := "jobs/" + id + "/" + entry.Name()
			// Folders are for work that is going on.
			if !entry.Type().IsRegular() || entry.Name() == "input" || !songFile.MatchString(name) {
				continue
			}
			if err := w.file(ctx, name, filepath.Join(dir, "jobs", id, entry.Name())); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	// Songs leave the database before their files are deleted.
	now, err := live.JobStates(ctx)
	if err != nil {
		return err
	}
	for _, id := range done {
		if _, ok := now[id]; !ok {
			if err := drop(id); err != nil {
				return err
			}
		}
	}
	return nil
}

// workFolder makes a folder for temporary files, and removes those of runs that were cut
// off: they hold a copy of the database.
func workFolder(dir string) (string, error) {
	if old, err := filepath.Glob(filepath.Join(dir, temporary+"*")); err == nil {
		for _, path := range old {
			if info, err := os.Stat(path); err == nil && time.Since(info.ModTime()) > 24*time.Hour {
				os.RemoveAll(path)
			}
		}
	}
	return os.MkdirTemp(dir, temporary) // only for this user
}

// --- Reading one ---------------------------------------------------------

// read goes through a backup and hands every file except the label and the checksums to
// `keep`. It returns an error unless everything is there and unchanged. Nothing in the file
// is trusted: it may have been anywhere.
func read(ctx context.Context, from io.Reader, keep func(name string, modified time.Time, content io.Reader) error) (Info, error) {
	archive := tar.NewReader(reader{ctx, from})
	var info Info
	sums := map[string]string{}
	for {
		header, err := archive.Next()
		if errors.Is(err, io.EOF) && !info.Created.IsZero() {
			return Info{}, errIncomplete
		}
		if err != nil {
			if info.Created.IsZero() && ctx.Err() == nil {
				return Info{}, errors.New("this isn't a backup of Extractor Tractor")
			}
			return Info{}, unreadable(err)
		}
		name := header.Name
		if first := info.Created.IsZero(); first != (name == labelName) || header.Typeflag != tar.TypeReg {
			if first {
				return Info{}, errors.New("this isn't a backup of Extractor Tractor")
			}
			return Info{}, fmt.Errorf("the backup has something in it that doesn't belong there: %q", name)
		}
		if _, twice := sums[name]; twice {
			return Info{}, fmt.Errorf("the backup has %q twice", name)
		}
		sum := sha256.New()
		content := io.TeeReader(archive, sum)
		switch {
		case name == labelName:
			var about label
			if err := json.NewDecoder(io.LimitReader(content, maxText)).Decode(&about); err != nil || about.Created.IsZero() {
				return Info{}, errors.New("this isn't a backup of Extractor Tractor")
			}
			if about.Format != format {
				return Info{}, errors.New("this backup was made by a newer version; update this program first")
			}
			info.Created, info.Program = about.Created, about.Program
		case name == sumsName:
			text, err := io.ReadAll(io.LimitReader(archive, maxText))
			if err != nil {
				return Info{}, unreadable(err)
			}
			return info, compare(sums, string(text))
		case name == store.File, slices.Contains(keyFiles, name), songFile.MatchString(name):
			if err := keep(name, header.ModTime, content); err != nil {
				return Info{}, unreadable(err)
			}
		default:
			return Info{}, fmt.Errorf("the backup has something in it that doesn't belong there: %q", name)
		}
		if _, err := io.Copy(io.Discard, content); err != nil { // what is left of it
			return Info{}, unreadable(err)
		}
		sums[name] = hex.EncodeToString(sum.Sum(nil))
		info.Files++
		info.Bytes += header.Size
	}
}

var errIncomplete = errors.New("the backup isn't complete: its end is missing")

func unreadable(err error) error {
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return errIncomplete
	}
	return fmt.Errorf("read the backup: %w", err)
}

// compare checks the files that were read against the list.
func compare(sums map[string]string, list string) error {
	if _, ok := sums[store.File]; !ok {
		return errors.New("the backup has no database")
	}
	listed := 0
	for line := range strings.Lines(list) {
		parts := sumLine.FindStringSubmatch(strings.TrimSuffix(line, "\n"))
		if parts == nil || sums[parts[2]] != parts[1] {
			return errors.New("the backup is damaged: its checksums don't match")
		}
		listed++
	}
	if listed != len(sums) {
		return errors.New("the backup is damaged: its checksums don't match")
	}
	return nil
}

// Check reads a backup and says whether it is complete and undamaged.
func Check(ctx context.Context, from io.Reader) (Info, error) {
	return read(ctx, from, func(string, time.Time, io.Reader) error { return nil })
}

// Restore puts a backup into dir, where nothing may be running. With replace it can take
// the place of a site there, which is moved to a folder of its own. Unless it returns
// without an error, everything is as it was.
func Restore(ctx context.Context, from io.Reader, dir string, replace bool) (Info, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Info{}, err
	}
	occupied, err := belongings(dir)
	if err != nil {
		return Info{}, err
	}
	if slices.Contains(occupied, store.File) {
		if !replace {
			return Info{}, ErrExists
		}
		if err := store.Idle(ctx, dir); err != nil {
			return Info{}, err
		}
	}
	work, err := workFolder(dir)
	if err != nil {
		return Info{}, err
	}
	defer os.RemoveAll(work)
	info, err := unpack(ctx, from, work)
	if err != nil {
		return Info{}, err
	}

	restored, err := store.Open(ctx, work)
	if err != nil {
		return Info{}, err
	}
	defer restored.Close()
	if err := restored.Check(ctx); err != nil {
		return Info{}, err
	}
	totals, err := restored.Totals(ctx)
	if err != nil {
		return Info{}, err
	}
	info.Users, info.Songs = totals.Users, totals.Songs
	if err := restored.Close(); err != nil {
		return Info{}, err
	}

	// Reading may have taken a while. From here on it is quick.
	if occupied, err = belongings(dir); err != nil {
		return Info{}, err
	}
	if slices.Contains(occupied, store.File) {
		if !replace {
			return Info{}, ErrExists
		}
		if err := store.Idle(ctx, dir); err != nil {
			return Info{}, err
		}
		if occupied, err = belongings(dir); err != nil {
			return Info{}, err
		}
	}
	var moves [][2]string
	if len(occupied) > 0 {
		info.Aside = filepath.Join(dir, "before-restore-"+time.Now().UTC().Format("20060102-150405"))
		if err := os.Mkdir(info.Aside, 0o700); err != nil {
			return Info{}, err
		}
		for _, name := range occupied {
			moves = append(moves, [2]string{filepath.Join(dir, name), filepath.Join(info.Aside, name)})
		}
	}
	arrived, err := belongings(work)
	if err != nil {
		return Info{}, err
	}
	for _, name := range arrived {
		moves = append(moves, [2]string{filepath.Join(work, name), filepath.Join(dir, name)})
	}
	for i, move := range moves {
		if err := rename(move[0], move[1]); err != nil {
			for _, back := range slices.Backward(moves[:i]) {
				err = errors.Join(err, rename(back[1], back[0]))
			}
			if info.Aside != "" {
				os.Remove(info.Aside) // unless something is still in it
			}
			return Info{}, err
		}
	}
	return info, nil
}

// belongings returns which files and folders of the web application are in dir. The
// database comes last: without it, a folder counts as empty.
func belongings(dir string) ([]string, error) {
	var found []string
	for _, name := range append(slices.Clone(keyFiles), "jobs", store.File+"-wal", store.File+"-shm", store.File) {
		switch _, err := os.Lstat(filepath.Join(dir, name)); {
		case err == nil:
			found = append(found, name)
		case !errors.Is(err, os.ErrNotExist):
			return nil, err
		}
	}
	return found, nil
}

func unpack(ctx context.Context, from io.Reader, work string) (Info, error) {
	root, err := os.OpenRoot(work) // no name in the backup can lead out of it
	if err != nil {
		return Info{}, err
	}
	defer root.Close()
	if err := root.Mkdir("jobs", 0o700); err != nil {
		return Info{}, err
	}
	return read(ctx, from, func(name string, modified time.Time, content io.Reader) error {
		if parts := songFile.FindStringSubmatch(name); parts != nil {
			if err := root.Mkdir("jobs/"+parts[1], 0o700); err != nil && !errors.Is(err, os.ErrExist) {
				return err
			}
		}
		file, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		defer file.Close()
		if _, err := io.Copy(file, content); err != nil {
			return err
		}
		if err := file.Close(); err != nil {
			return err
		}
		return root.Chtimes(name, modified, modified)
	})
}

var rename = os.Rename // tests let it fail

// reader stops when ctx does.
type reader struct {
	ctx  context.Context
	from io.Reader
}

func (r reader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.from.Read(p)
}
