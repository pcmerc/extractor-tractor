package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/pcmerc/extractor-tractor/internal/catalog"
	"github.com/pcmerc/extractor-tractor/internal/engine"
	"github.com/pcmerc/extractor-tractor/internal/media"
	"github.com/pcmerc/extractor-tractor/internal/music"
)

func cmdUpdate(ctx context.Context, args []string) error {
	flags := newFlags("update", "[options] FOLDER...", "Add what newer versions find out to folders that an older \"separate\" created: the chords and\n"+
		"where bars begin, the suggested sections, the tuning and the guitar track in two parts. The tracks themselves\n"+
		"stay as they are.")
	chordsFor := flags.String("chords-for", "", "write the chords for a guitar with a capo (capo1 to capo11) or an instrument in B♭, E♭ or F (bb, eb, f)")
	force := flags.Bool("force", false, "replace the list of chords and the parts of the guitar track if they exist")
	maxLength := flags.Duration("max-length", 30*time.Minute, "refuse longer recordings")
	var backend backendOptions
	backend.add(flags)
	folders, err := parse(flags, args)
	if err != nil {
		return err
	}
	if len(folders) == 0 {
		flags.Usage()
		return errUsage
	}
	instrument := music.Instrument(*chordsFor)
	if !instrument.Valid() {
		return fmt.Errorf("unknown instrument %q: use capo1 to capo11, bb, eb or f", *chordsFor)
	}
	updater, done, err := backend.open()
	if err != nil {
		return err
	}
	defer done()

	failed := 0
	for _, folder := range folders {
		if err := updateOne(ctx, updater, folder, *force, instrument, *maxLength); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			fmt.Fprintf(os.Stderr, "%s: %v\n", folder, err)
			failed++
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d songs failed", failed, len(folders))
	}
	return nil
}

// separated finds the tracks in a folder, all of them in the same format, and the
// model that made them.
func separated(folder string) (map[string]string, catalog.Model, media.Format, error) {
	var tracks map[string]string
	var model catalog.Model
	var format media.Format
	for _, name := range []string{"flac", "wav", "mp3"} { // the best first
		for _, candidate := range catalog.Models {
			found := map[string]string{}
			for _, stem := range candidate.Stems {
				path := filepath.Join(folder, stem+"."+name)
				if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
					found[stem] = path
				}
			}
			// The tracks of one model can be among those of another.
			if len(found) == len(candidate.Stems) && len(found) > len(tracks) {
				tracks, model = found, candidate
				format, _ = media.FindFormat(name)
			}
		}
		if tracks != nil {
			return tracks, model, format, nil
		}
	}
	return nil, model, format, errors.New("no complete set of tracks in it")
}

func updateOne(ctx context.Context, updater engine.Backend, folder string, force bool, instrument music.Instrument, maxLength time.Duration) error {
	tracks, model, format, err := separated(folder)
	if err != nil {
		return err
	}
	parts := partFiles("." + format.Ext)
	kept := !force && slices.ContainsFunc(parts, func(name string) bool {
		_, err := os.Lstat(filepath.Join(folder, name))
		return err == nil
	})
	partial, err := os.MkdirTemp(folder, ".partial-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(partial)
	line := newStatusLine(filepath.Base(folder))
	result, err := updater.Update(ctx, engine.UpdateRequest{Tracks: tracks, OutDir: partial, Model: model, Formats: []media.Format{format}, MaxDuration: maxLength}, line.progress)
	line.clear()
	if err != nil {
		return err
	}
	if kept {
		result.Parts, result.Unsplit = nil, ""
	}
	chords, err := placeFindings(folder, partial, result, parts, force, instrument)
	if err != nil {
		return err
	}
	fmt.Println(folder)
	if kept {
		fmt.Printf("  kept the %s that were there\n", partsFolder)
	}
	printFindings(result, parts, chords)
	return nil
}
