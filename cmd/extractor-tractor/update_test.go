package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pcmerc/extractor-tractor/internal/catalog"
	"github.com/pcmerc/extractor-tractor/internal/engine"
	"github.com/pcmerc/extractor-tractor/internal/enginetest"
	"github.com/pcmerc/extractor-tractor/internal/media"
)

func TestUpdateOne(t *testing.T) {
	song, out, backend := enginetest.Song(t, "wav"), t.TempDir(), enginetest.New(t, enginetest.Works)
	model, _ := catalog.Find("6stem")
	mp3, _ := media.FindFormat("mp3")
	if err := separateOne(t.Context(), backend, song, out, false, "", engine.Request{Input: song, Model: model, Formats: []media.Format{mp3}, MaxDuration: time.Minute}); err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(out, strings.TrimSuffix(filepath.Base(song), ".wav")+" - stems")
	sheet, middle := filepath.Join(folder, "chords.txt"), filepath.Join(folder, partsFolder, engine.GuitarMiddle+".mp3")
	update := func(mode string, force bool) error {
		return updateOne(t.Context(), enginetest.New(t, mode), folder, force, "", time.Minute)
	}
	read := func(path string) string {
		data, _ := os.ReadFile(path)
		return string(data)
	}

	// As an old version left it.
	os.RemoveAll(filepath.Join(folder, partsFolder))
	os.Remove(sheet)
	vocals := read(filepath.Join(folder, "vocals.mp3"))
	if err := update(enginetest.Fails, false); err == nil {
		t.Error("a failing engine reported success")
	}
	if err := update(enginetest.Works, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(read(sheet), "Key: ") || len(read(middle)) < 1000 || read(filepath.Join(folder, "vocals.mp3")) != vocals {
		t.Errorf("chords %q, %d bytes for the middle", read(sheet), len(read(middle)))
	}
	if left, _ := filepath.Glob(filepath.Join(folder, ".partial-*")); len(left) != 0 {
		t.Errorf("left behind: %q", left)
	}

	// What is there stays, unless told otherwise.
	os.WriteFile(sheet, []byte("mine"), 0o600)
	os.WriteFile(middle, []byte("mine too"), 0o600)
	if err := update(enginetest.Works, false); err != nil || read(sheet) != "mine" || read(middle) != "mine too" {
		t.Errorf("%v, chords %q, middle %q", err, read(sheet), read(middle))
	}
	if err := update(enginetest.Works, true); err != nil || read(sheet) == "mine" || read(middle) == "mine too" {
		t.Errorf("with -force: %v, chords %q", err, read(sheet))
	}

	os.Remove(filepath.Join(folder, "drums.mp3"))
	if err := update(enginetest.Works, false); err == nil {
		t.Error("updated a song without drums")
	}
}
