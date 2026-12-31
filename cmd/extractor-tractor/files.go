package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/pcmerc/extractor-tractor/internal/catalog"
	"github.com/pcmerc/extractor-tractor/internal/engine"
	"github.com/pcmerc/extractor-tractor/internal/media"
	"github.com/pcmerc/extractor-tractor/internal/music"
)

func cmdSeparate(ctx context.Context, args []string) error {
	flags := newFlags("separate", "[options] FILE...", "Split songs into separate instrument tracks. Each song gets its own folder.")
	out := flags.String("o", ".", "`folder` to create the song folders in")
	modelID := flags.String("model", catalog.Default, "one of "+strings.Join(catalog.IDs(), ", "))
	formatName := flags.String("format", "flac", "flac, wav or mp3")
	chordsFor := flags.String("chords-for", "", "write the chords for a guitar with a capo (capo1 to capo11) or an instrument in B♭, E♭ or F (bb, eb, f)")
	force := flags.Bool("force", false, "replace tracks that exist already")
	maxLength := flags.Duration("max-length", 30*time.Minute, "refuse longer recordings")
	var backend backendOptions
	backend.add(flags)
	files, err := parse(flags, args)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		flags.Usage()
		return errUsage
	}
	model, ok := catalog.Find(*modelID)
	if !ok {
		return fmt.Errorf("unknown model %q: use %s", *modelID, strings.Join(catalog.IDs(), ", "))
	}
	format, ok := media.FindFormat(*formatName)
	if !ok {
		return fmt.Errorf("unknown format %q: use flac, wav or mp3", *formatName)
	}
	instrument := music.Instrument(*chordsFor)
	if !instrument.Valid() {
		return fmt.Errorf("unknown instrument %q: use capo1 to capo11, bb, eb or f", *chordsFor)
	}
	separator, done, err := backend.open()
	if err != nil {
		return err
	}
	defer done()

	failed := 0
	for _, file := range files {
		if err := separateOne(ctx, separator, file, *out, *force, instrument, engine.Request{Input: file, Model: model, Formats: []media.Format{format}, MaxDuration: *maxLength}); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			fmt.Fprintf(os.Stderr, "%s: %v\n", file, err)
			failed++
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d songs failed", failed, len(files))
	}
	return nil
}

// partsFolder is where the parts of the guitar track are. In a folder of their own,
// nobody mixes them with the whole guitar by accident.
const partsFolder = "guitar parts"

// chordSheet is the file next to the tracks that lists the chords.
const chordSheet = "chords.txt"

func separateOne(ctx context.Context, separator engine.Backend, file, out string, force bool, instrument music.Instrument, req engine.Request) error {
	if info, err := os.Stat(file); err != nil {
		return err
	} else if !info.Mode().IsRegular() {
		return errors.New("not a file")
	}
	base := filepath.Base(file)
	folder := filepath.Join(out, strings.TrimSuffix(base, filepath.Ext(base))+" - stems")
	ext := "." + req.Formats[0].Ext
	parts := partFiles(ext)
	if !force {
		names := []string{}
		for _, stem := range req.Model.Stems {
			names = append(names, stem+ext)
		}
		for _, name := range append(names, parts...) {
			path := filepath.Join(folder, name)
			if _, err := os.Lstat(path); err == nil {
				return fmt.Errorf("%s exists already; use -force to replace it", path)
			}
		}
	}
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return err
	}
	// Work next to the destination and move files in when all are complete, so
	// that stopping half-way never leaves broken tracks.
	partial, err := os.MkdirTemp(folder, ".partial-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(partial)
	req.OutDir = partial

	line := newStatusLine(base)
	result, err := separator.Separate(ctx, req, line.progress)
	line.clear()
	if err != nil {
		os.RemoveAll(partial)
		os.Remove(folder) // only succeeds if it is empty
		return err
	}
	for _, stem := range req.Model.Stems {
		name := stem + "." + req.Formats[0].Ext
		if err := os.Rename(filepath.Join(partial, name), filepath.Join(folder, name)); err != nil {
			return err
		}
	}
	for _, name := range parts {
		os.Remove(filepath.Join(folder, name)) // with -force, and perhaps from another version of the song
	}
	chords, err := placeFindings(folder, partial, result, parts, force, instrument)
	if err != nil {
		return err
	}
	fmt.Println(folder)
	for _, stem := range req.Model.Stems {
		i := slices.IndexFunc(result.Stems, func(s engine.Stem) bool { return s.Name == stem })
		note := ""
		if result.Stems[i].LevelDB < -35 {
			note = "  (barely present; probably not in the song)"
		}
		fmt.Printf("  %s.%s%s\n", stem, req.Formats[0].Ext, note)
	}
	printFindings(result, parts, chords)
	return nil
}

// partFiles lists the files for the parts of the guitar track, inside the folder of
// the song.
func partFiles(ext string) []string {
	return []string{filepath.Join(partsFolder, engine.GuitarMiddle+ext), filepath.Join(partsFolder, engine.GuitarSides+ext)}
}

// placeFindings moves the parts of the guitar track from partial into the folder of
// the song, and writes the chords there. It returns what to say about the chords.
func placeFindings(folder, partial string, result engine.Result, parts []string, force bool, instrument music.Instrument) (string, error) {
	if len(result.Parts) > 0 {
		if err := os.Mkdir(filepath.Join(folder, partsFolder), 0o755); err != nil && !errors.Is(err, os.ErrExist) {
			return "", err
		}
		for _, name := range parts {
			if err := os.Rename(filepath.Join(partial, filepath.Base(name)), filepath.Join(folder, name)); err != nil {
				return "", err
			}
		}
	}
	if result.Key == nil || len(result.Chords) == 0 {
		return "", nil
	}
	sheet := filepath.Join(folder, chordSheet)
	if _, err := os.Lstat(sheet); err == nil && !force {
		// The user may have corrected it since it was made.
		return "; kept the " + chordSheet + " that was there", nil
	}
	song := music.Song{Key: *result.Key, Chords: result.Chords, Sections: result.Sections, Beats: result.Beats, Bars: result.Bars}
	path := filepath.Join(partial, chordSheet)
	if err := os.WriteFile(path, []byte(song.Sheet(instrument)), 0o644); err != nil {
		return "", err
	}
	return "; chords are in " + chordSheet, os.Rename(path, sheet)
}

func printFindings(result engine.Result, parts []string, chords string) {
	if len(result.Parts) > 0 {
		for _, name := range parts {
			fmt.Printf("  %s\n", name)
		}
	} else if result.Unsplit == engine.UnsplitNarrow {
		fmt.Println("  the guitar track isn't split further: all of it sounds from the same place")
	}
	if result.BPM > 0 {
		bars := ""
		if result.Bars != nil {
			bars = fmt.Sprintf(", probably with %d beats in a bar", result.Bars.Beats)
		}
		fmt.Printf("  about %.0f BPM%s\n", result.BPM, bars)
	}
	if tuning := result.Tuning; tuning != nil && max(*tuning, -*tuning) >= engine.OutOfTune {
		direction := "flat"
		if *tuning > 0 {
			direction = "sharp"
		}
		fmt.Printf("  %d cents %s; \"mix -key %+.2f\" corrects that\n", max(*tuning, -*tuning), direction, -float64(*tuning)/100)
	}
	if chords != "" {
		fmt.Printf("  probably in %s%s\n", result.Key, chords)
	}
}

// statusLine shows progress on one line of a terminal, and nothing elsewhere.
type statusLine struct {
	name     string
	terminal bool
	last     string
}

func newStatusLine(name string) *statusLine {
	return &statusLine{name: name, terminal: term.IsTerminal(int(os.Stderr.Fd()))}
}

var stageNames = map[string]string{
	engine.StageSending: "sending", engine.StageDecoding: "reading", engine.StageLoading: "loading the model",
	engine.StageSeparating: "separating", engine.StageAnalysing: "listening", engine.StageEncoding: "writing tracks", engine.StageReceiving: "receiving tracks",
}

func (s *statusLine) progress(p engine.Progress) {
	if !s.terminal {
		return
	}
	text := fmt.Sprintf("%s: %s", s.name, stageNames[p.Stage])
	if p.Stage != engine.StageDecoding && p.Stage != engine.StageLoading && p.Stage != engine.StageAnalysing {
		text += fmt.Sprintf(" %3.0f%%", p.Fraction*100)
	}
	if text != s.last {
		s.last = text
		fmt.Fprintf(os.Stderr, "\r\x1b[K%s", text)
	}
}

func (s *statusLine) clear() {
	if s.terminal {
		fmt.Fprint(os.Stderr, "\r\x1b[K")
	}
}

// guitarSplits are the two ways to split the guitar track. The parts of each add up
// to about the whole.
var guitarSplits = [][]string{{engine.GuitarMiddle, engine.GuitarSides}, {engine.GuitarLead, engine.GuitarRhythm}}

// choose returns the paths of what is to be mixed, from the tracks and the parts of
// the guitar track that were found. Muting a part leaves the other one in place of
// the whole guitar.
func choose(found, parts map[string]string, muted, kept []string) ([]string, error) {
	wanted := kept
	if len(kept) == 0 {
		for name := range found {
			if !slices.Contains(muted, name) {
				wanted = append(wanted, name)
			}
		}
	}
	isPart := func(name string) bool { return found[name] == "" }
	used := 0
	for _, split := range guitarSplits {
		among := func(names []string) bool {
			return slices.ContainsFunc(split, func(part string) bool { return isPart(part) && slices.Contains(names, part) })
		}
		if among(kept) {
			used++
		}
		if !among(muted) {
			continue
		}
		used++
		i := slices.Index(wanted, "guitar")
		if i < 0 {
			continue // all of it is muted
		}
		wanted = slices.Delete(wanted, i, i+1)
		for _, part := range split {
			if parts[part] != "" && !slices.Contains(muted, part) {
				wanted = append(wanted, part)
			}
		}
	}
	if used > 1 {
		return nil, errors.New("use the parts of the guitar track from one way to split it: middle and sides, or lead and rhythm")
	}
	if used > 0 && slices.Contains(wanted, "guitar") {
		return nil, errors.New("use the guitar track or a part of it, not both")
	}
	var paths []string
	for _, name := range wanted {
		paths = append(paths, cmp.Or(found[name], parts[name]))
	}
	slices.Sort(paths)
	return slices.Compact(paths), nil
}

func cmdMix(ctx context.Context, args []string) error {
	flags := newFlags("mix", "[options] FOLDER", "Make one backing track from a folder that \"separate\" created.")
	mute := flags.String("mute", "", "tracks to leave out, such as `guitar,vocals`, or a part of the guitar track, such as guitar-middle")
	only := flags.String("only", "", "use just these tracks, such as `drums,bass`")
	speed := flags.Float64("speed", 1, "playing speed from 0.25 to 4; the pitch stays the same")
	key := flags.Float64("key", 0, "key change in `semitones`, from -12 to 12")
	out := flags.String("o", "", "output `file` (default: \"backing track.mp3\" in the folder)")
	force := flags.Bool("force", false, "replace the output file if it exists")
	rest, err := parse(flags, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		flags.Usage()
		return errUsage
	}
	switch {
	case *mute != "" && *only != "":
		return errors.New("use either -mute or -only")
	case !(*speed >= 0.25 && *speed <= 4):
		return errors.New("-speed must be between 0.25 and 4")
	case !(*key >= -12 && *key <= 12):
		return errors.New("-key must be between -12 and 12")
	}

	folder, err := filepath.Abs(rest[0])
	if err != nil {
		return err
	}
	found := map[string]string{}
	for _, model := range catalog.Models {
		for _, stem := range model.Stems {
			for _, ext := range []string{"wav", "flac", "mp3"} {
				path := filepath.Join(folder, stem+"."+ext)
				if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && found[stem] == "" {
					found[stem] = path
				}
			}
		}
	}
	if len(found) == 0 {
		return fmt.Errorf("no separated tracks in %s", folder)
	}
	parts := map[string]string{}
	for _, name := range slices.Concat(guitarSplits...) {
		for _, ext := range []string{"wav", "flac", "mp3"} {
			path := filepath.Join(folder, partsFolder, name+"."+ext)
			if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && parts[name] == "" {
				parts[name] = path
			}
		}
	}
	names := func(list string) ([]string, error) {
		var names []string
		for name := range strings.SplitSeq(list, ",") {
			if name = strings.ToLower(strings.TrimSpace(name)); name == "" {
				continue
			}
			if found[name] == "" && parts[name] == "" {
				return nil, fmt.Errorf("there is no %q track in %s", name, folder)
			}
			names = append(names, name)
		}
		return names, nil
	}
	muted, err := names(*mute)
	if err != nil {
		return err
	}
	kept, err := names(*only)
	if err != nil {
		return err
	}
	stems, err := choose(found, parts, muted, kept)
	if err != nil {
		return err
	}

	target := *out
	if target == "" {
		target = filepath.Join(folder, "backing track.mp3")
	}
	if target, err = filepath.Abs(target); err != nil {
		return err
	}
	format, ok := media.FindFormat(strings.TrimPrefix(strings.ToLower(filepath.Ext(target)), "."))
	if !ok {
		return errors.New("the output file must end in .mp3, .flac or .wav")
	}
	if _, err := os.Lstat(target); err == nil && !*force {
		return fmt.Errorf("%s exists already; use -force to replace it", target)
	}
	tools, err := media.Find()
	if err != nil {
		return err
	}
	// ffmpeg may write only to its own folder, not to the user's.
	work, err := os.MkdirTemp(filepath.Dir(target), ".partial-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	partial := filepath.Join(work, "mix."+format.Ext)
	if err := tools.Mix(ctx, stems, partial, media.MixOptions{Speed: *speed, Semitones: *key, Format: format}); err != nil {
		return err
	}
	if err := os.Rename(partial, target); err != nil {
		return err
	}
	fmt.Println(target)
	return nil
}
