package music

import (
	"strings"
	"testing"
)

func TestBarsAreValid(t *testing.T) {
	for _, bars := range []Bars{{4, []int{0}}, {4, []int{1, 5, 9}}, {3, []int{2, 5, 7}}, {12, []int{9}}} {
		if !bars.Valid(10) {
			t.Errorf("%v is not valid", bars)
		}
	}
	for _, bars := range []Bars{{}, {4, nil}, {1, []int{0}}, {13, []int{0}}, {4, []int{-1, 3}}, {4, []int{3, 3}}, {4, []int{5, 1}}, {4, []int{10}}} {
		if bars.Valid(10) {
			t.Errorf("%v is valid", bars)
		}
	}
}

// The same song as in internal/web/jstest/bars.test.mjs.
func TestChart(t *testing.T) {
	beats := make([]float64, 17)
	for i := range beats {
		beats[i] = 0.5 + float64(i)/2
	}
	song := Song{
		Key: Key{0, false}, Beats: beats, Bars: &Bars{4, []int{1, 5, 9, 13}},
		Chords:   []Chord{{0, 0, Maj}, {1.02, 5, Maj}, {3, 7, Maj}, {4, 9, Min}, {4.76, 0, Maj}, {5.05, 2, Min7}, {7.98, 4, Maj}},
		Sections: []Section{{0, Intro}, {4.9, Verse}},
	}
	chart := func(instrument Instrument) string {
		_, chart, _ := strings.Cut(song.Sheet(instrument), "\nBar by bar")
		return chart
	}
	want := `, with 4 beats in most bars:

Intro
     | C      |
   1 | F      | G Am C |

Verse
   3 | Dm7    | Dm7 E  |
`
	if got := chart(""); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	if got := chart("capo2"); !strings.Contains(got, "   1 | E♭      | F Gm B♭ |\n") {
		t.Errorf("for a capo: %s", got)
	}

	song.Bars, song.Sections = &Bars{4, []int{0, 4, 8, 12, 16}}, nil
	want = ", with 4 beats in most bars:\n   1 | C F      | F G Am   | Am C Dm7 | Dm7 E    |\n   5 | E        |\n"
	if got := chart(""); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	song.Bars = &Bars{4, []int{99}}
	if got := chart(""); got != "" {
		t.Errorf("bars beyond the song: %s", got)
	}
}
