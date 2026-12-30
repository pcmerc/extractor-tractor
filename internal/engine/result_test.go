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
		"complete":           func(r *Result) { r.Tuning, r.Bars = new(-50), &music.Bars{Beats: 2, Starts: []int{0, 2}} },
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
		"bar after the end":  func(r *Result) { r.Bars = &music.Bars{Beats: 2, Starts: []int{0, 3}} },
		"no beats in a bar":  func(r *Result) { r.Bars = &music.Bars{Starts: []int{0}} },
		"bars without beats": func(r *Result) { r.Beats, r.Bars = nil, &music.Bars{Beats: 4, Starts: []int{0}} },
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
		"tuning":           func(r *Result) { r.Tuning = new(51) },
		"chords at once":   func(r *Result) { r.Chords[1].Start = 0 },
		"chord too late":   func(r *Result) { r.Chords[1].Start = 1e9 },
	} {
		if err := result(change).validate(model); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestValidateParts(t *testing.T) {
	six, _ := catalog.Find("6stem")
	four, _ := catalog.Find("4stem")
	good := []Stem{{GuitarMiddle, -9}, {GuitarSides, -12}}
	for name, c := range map[string]struct {
		model   catalog.Model
		parts   []Stem
		unsplit string
		ok      bool
	}{
		"both":                 {six, good, "", true},
		"none":                 {six, nil, UnsplitNarrow, true},
		"from an old engine":   {six, nil, "", true},
		"one":                  {six, good[:1], "", false},
		"twice the same":       {six, []Stem{good[0], good[0]}, "", false},
		"name that escapes":    {six, []Stem{good[0], {"../../evil", 0}}, "", false},
		"name of another stem": {six, []Stem{good[0], {"vocals", 0}}, "", false},
		"level":                {six, []Stem{good[0], {GuitarSides, math.NaN()}}, "", false},
		"without a guitar":     {four, good, "", false},
		"both and a reason":    {six, good, UnsplitNarrow, false},
		"unknown reason":       {six, nil, "<script>", false},
	} {
		r := Result{Seconds: 10, Parts: c.parts, Unsplit: c.unsplit}
		for _, stem := range c.model.Stems {
			r.Stems = append(r.Stems, Stem{Name: stem})
		}
		if err := r.validate(c.model); (err == nil) != c.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}
