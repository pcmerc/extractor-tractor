package engine

import (
	"math"
	"testing"

	"github.com/pcmerc/extractor-tractor/internal/catalog"
	"github.com/pcmerc/extractor-tractor/internal/music"
)

// Results may come from another machine and end up in other people's browsers.
func TestValidate(t *testing.T) {
	model, _ := catalog.Find("4stem")
	result := func(change func(*Result)) Result {
		r := Result{Seconds: 10, BPM: 120, Beats: []float64{0, 0.5, 1}, Key: &music.Key{Root: 11}, Chords: []music.Chord{{Start: 0, Kind: music.Maj}, {Start: 1, Root: 11, Kind: music.Silent}},
			Sections: []music.Section{{Start: 0, Kind: music.Intro}, {Start: 5, Kind: music.Verse}}}
		for _, name := range model.Stems {
			r.Stems = append(r.Stems, Stem{Name: name, LevelDB: -3})
		}
		change(&r)
		return r
	}
	for name, change := range map[string]func(*Result){
		"complete":           func(*Result) {},
		"from an old engine": func(r *Result) { r.Beats, r.Key, r.Chords, r.Sections = nil, nil, nil, nil },
	} {
		if err := result(change).validate(model); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, change := range map[string]func(*Result){
		"missing stem":       func(r *Result) { r.Stems = r.Stems[1:] },
		"same stem twice":    func(r *Result) { r.Stems[0] = r.Stems[1] },
		"level":              func(r *Result) { r.Stems[0].LevelDB = math.NaN() },
		"length":             func(r *Result) { r.Seconds = math.Inf(1) },
		"beats out of order": func(r *Result) { r.Beats[2] = 0.5 },
		"beat before start":  func(r *Result) { r.Beats[0] = -0.1 },
		"key":                func(r *Result) { r.Key.Root = 12 },
		"root":               func(r *Result) { r.Chords[0].Root = -1 },
		"kind":               func(r *Result) { r.Chords[0].Kind = "<script>" },
		"kind of section":    func(r *Result) { r.Sections[0].Kind = "<b>" },
		"too many sections": func(r *Result) {
			for i := range maxSections {
				r.Sections = append(r.Sections, music.Section{Start: 6 + float64(i), Kind: music.Verse})
			}
		},
		"sections at once": func(r *Result) { r.Sections[1].Start = 0 },
		"chords at once":   func(r *Result) { r.Chords[1].Start = 0 },
		"chord too late":   func(r *Result) { r.Chords[1].Start = 1e9 },
	} {
		if err := result(change).validate(model); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
