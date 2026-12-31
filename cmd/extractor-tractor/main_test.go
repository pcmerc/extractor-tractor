package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/pcmerc/extractor-tractor/internal/catalog"
	"github.com/pcmerc/extractor-tractor/internal/engine"
	"github.com/pcmerc/extractor-tractor/internal/enginetest"
	"github.com/pcmerc/extractor-tractor/internal/media"
	"github.com/pcmerc/extractor-tractor/internal/musicaitest"
)

func TestMain(m *testing.M) { enginetest.Main(m) }

func TestParseAllowsOptionsAnywhere(t *testing.T) {
	flags := newFlags("test", "", "")
	out := flags.String("o", "", "")
	force := flags.Bool("force", false, "")
	rest, err := parse(flags, []string{"a.mp3", "-o", "x", "b.mp3", "--force", "--", "-c.mp3", "--"})
	if err != nil || *out != "x" || !*force || !slices.Equal(rest, []string{"a.mp3", "b.mp3", "-c.mp3", "--"}) {
		t.Errorf("got %q, -o %q, -force %v, %v", rest, *out, *force, err)
	}
}

func TestSeparateOne(t *testing.T) {
	backend, song, out := enginetest.New(t, enginetest.Works), enginetest.Song(t, "wav"), t.TempDir()
	model, _ := catalog.Find("4stem")
	flac, _ := media.FindFormat("flac")
	mp3, _ := media.FindFormat("mp3")
	runAs := func(format media.Format, backend engine.Backend, force bool) error {
		return separateOne(context.Background(), backend, song, out, force, "capo2",
			engine.Request{Input: song, Model: model, Formats: []media.Format{format}, MaxDuration: 60e9})
	}
	run := func(backend engine.Backend, force bool) error { return runAs(flac, backend, force) }
	folder := filepath.Join(out, strings.TrimSuffix(filepath.Base(song), ".wav")+" - stems")

	if err := run(enginetest.New(t, enginetest.Fails), false); err == nil {
		t.Error("a failing engine reported success")
	}
	if _, err := os.Stat(folder); !os.IsNotExist(err) {
		t.Error("a failure left its folder behind")
	}
	if err := run(backend, false); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(folder)
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	if !slices.Equal(names, []string{"bass.flac", "chords.txt", "drums.flac", "other.flac", "vocals.flac"}) {
		t.Errorf("got %q", names)
	}
	if sheet, _ := os.ReadFile(filepath.Join(folder, "chords.txt")); !strings.Contains(string(sheet), "Key: G minor") || !strings.Contains(string(sheet), "\nIntro\n  0:00.0  Gm\n\nVerse\n  0:01.2  E♭\n") ||
		!strings.Contains(string(sheet), "\nBar by bar, with 4 beats in most bars:\n") {
		t.Errorf("chords: %q", sheet)
	}
	if err := run(backend, false); err == nil {
		t.Error("existing tracks were replaced without -force")
	}
	// Corrections by hand survive making the tracks in another format.
	sheet := filepath.Join(folder, "chords.txt")
	os.WriteFile(sheet, []byte("mine"), 0o600)
	if err := runAs(mp3, backend, false); err != nil {
		t.Error(err)
	}
	if got, _ := os.ReadFile(sheet); string(got) != "mine" {
		t.Errorf("chords.txt was replaced without -force: %q", got)
	}
	if err := run(backend, true); err != nil {
		t.Error(err)
	}
	if got, _ := os.ReadFile(sheet); string(got) == "mine" {
		t.Error("chords.txt was not replaced with -force")
	}

	mix := filepath.Join(out, "mix.wav")
	if err := cmdMix(context.Background(), []string{folder, "-mute", "vocals, drums", "-speed", "0.75", "-o", mix}); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(mix); err != nil {
		t.Error(err)
	}
	for _, args := range [][]string{
		{folder, "-mute", "../../etc/passwd", "-force"}, {folder, "-mute", "vocals,drums,bass,other", "-force"},
		{folder, "-speed", "NaN", "-force"}, {folder, "-o", mix}, {folder, "-o", filepath.Join(out, "mix.sh")}, {out},
	} {
		if err := cmdMix(context.Background(), args); err == nil {
			t.Errorf("mix %q succeeded", args)
		}
	}
}

func TestCreateToken(t *testing.T) {
	path := filepath.Join(t.TempDir(), "engine")
	if err := createToken(path); err != nil {
		t.Fatal(err)
	}
	first, err := readSecret(path)
	if err != nil || len(first) < 32 {
		t.Errorf("token %q, %v", first, err)
	}
	if info, _ := os.Stat(path); runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", info.Mode())
	}
	if err := createToken(path); err != nil {
		t.Fatal(err)
	}
	if again, _ := readSecret(path); again != first {
		t.Error("an existing token was replaced")
	}
	if entries, _ := os.ReadDir(filepath.Dir(path)); len(entries) != 1 {
		t.Errorf("left %v behind", entries)
	}
}

func TestGuitarParts(t *testing.T) {
	song, out := enginetest.Song(t, "wav"), t.TempDir()
	model, _ := catalog.Find("6stem")
	flac, _ := media.FindFormat("flac")
	run := func(mode string, force bool) error {
		return separateOne(context.Background(), enginetest.New(t, mode), song, out, force, "", engine.Request{Input: song, Model: model, Formats: []media.Format{flac}, MaxDuration: 60e9})
	}
	folder := filepath.Join(out, strings.TrimSuffix(filepath.Base(song), ".wav")+" - stems")
	files := func() string {
		entries, _ := os.ReadDir(filepath.Join(folder, "guitar parts"))
		names := []string{}
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		return strings.Join(names, " ")
	}
	if err := run(enginetest.Works, false); err != nil || files() != "guitar-middle.flac guitar-sides.flac" {
		t.Fatalf("%v, %q", err, files())
	}
	for i, args := range [][]string{{"-mute", "guitar-middle"}, {"-only", "guitar-sides,drums"}} {
		mix := filepath.Join(out, string(rune('a'+i))+".wav")
		if err := cmdMix(context.Background(), append(args, "-o", mix, folder)); err != nil {
			t.Errorf("%q: %v", args, err)
		}
	}

	service := musicaitest.New(t)
	tools, _ := media.Find()
	split := guitarSplit{client: service.Client(), tools: tools, key: musicaitest.Key}
	if err := split.run(context.Background(), folder); err == nil || !strings.Contains(err.Error(), "-workflow "+musicaitest.Workflow) {
		t.Errorf("without a workflow: %v", err)
	}
	split.workflow = musicaitest.Workflow
	service.Answer = []byte("this is not music, sorry")
	if err := split.run(context.Background(), folder); err == nil || !strings.Contains(err.Error(), "-job job-1") {
		t.Errorf("junk: %v", err)
	}
	service.Answer, split.id = nil, "job-1"
	if err := split.run(context.Background(), folder); err != nil || files() != "guitar-lead.flac guitar-middle.flac guitar-rhythm.flac guitar-sides.flac" {
		t.Errorf("%v, %q", err, files())
	}
	if started, deleted := service.Seen(); started != 1 || !slices.Equal(deleted, []string{"job-1"}) {
		t.Errorf("started %d, deleted %v", started, deleted)
	}
	if err := split.run(context.Background(), folder); err == nil {
		t.Error("existing parts were replaced without -force")
	}

	// Parts of another version of the song don't stay, but what was paid for does.
	if err := run(enginetest.Narrow, true); err != nil || files() != "guitar-lead.flac guitar-rhythm.flac" {
		t.Errorf("%v, %q", err, files())
	}
	if hidden, _ := filepath.Glob(filepath.Join(folder, ".partial-*")); len(hidden) > 0 {
		t.Errorf("left %q behind", hidden)
	}
}

func TestChoose(t *testing.T) {
	found := map[string]string{"drums": "D", "bass": "B", "guitar": "G"}
	parts := map[string]string{"guitar-middle": "GM", "guitar-sides": "GS", "guitar-lead": "GL", "guitar-rhythm": "GR"}
	for _, c := range []struct{ mute, only, want string }{
		{"", "", "B D G"},
		{"drums", "", "B G"},
		{"guitar", "", "B D"},
		{"guitar-middle", "", "B D GS"},
		{"bass,guitar-rhythm", "", "D GL"},
		{"guitar-middle,guitar-sides", "", "B D"},
		{"guitar,guitar-middle", "", "B D"},
		{"", "guitar-lead,drums", "D GL"},
		{"guitar-middle,guitar-lead", "", "error"},
		{"", "guitar,guitar-lead", "error"},
		{"", "guitar-sides,guitar-lead", "error"},
	} {
		split := func(list string) []string { return strings.FieldsFunc(list, func(r rune) bool { return r == ',' }) }
		paths, err := choose(found, parts, split(c.mute), split(c.only))
		got := strings.Join(paths, " ")
		if err != nil {
			got = "error"
		}
		if got != c.want {
			t.Errorf("-mute %q -only %q: got %q, want %q", c.mute, c.only, got, c.want)
		}
	}
}
