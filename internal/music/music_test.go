package music

import (
	"fmt"
	"strings"
	"testing"
)

func TestNames(t *testing.T) {
	c, a, e, g, ab, fsharpMinor := Key{0, false}, Key{9, false}, Key{4, false}, Key{7, true}, Key{8, false}, Key{6, true}
	for got, want := range map[string]string{
		fmt.Sprint(c): "C major", fmt.Sprint(g): "G minor", fmt.Sprint(ab): "A♭ major", fmt.Sprint(fsharpMinor): "F♯ minor",
		fmt.Sprint(Key{10, true}): "B♭ minor", fmt.Sprint(Key{1, true}): "C♯ minor", fmt.Sprint(Key{1, false}): "D♭ major",
		fmt.Sprint(c.Up(-1)): "B major", fmt.Sprint(g.Up(14)): "A minor",
		c.Name(Chord{0, 9, Min}): "Am", c.Name(Chord{0, 10, Maj}): "B♭", c.Name(Chord{0, 6, Min7}): "F♯m7", c.Name(Chord{0, 0, Silent}): "–",
		a.Name(Chord{0, 6, Min}): "F♯m", a.Name(Chord{0, 10, Maj7}): "B♭maj7", e.Name(Chord{0, 11, Seven}): "B7", e.Name(Chord{0, 8, Min}): "G♯m",
		c.Name(Chord{0, 11, "min7b5"}): "Bm7♭5", c.Name(Chord{0, 2, "sus4"}): "Dsus4", c.Name(Chord{0, 7, "9"}): "G9", c.Name(Chord{0, 4, "min6"}): "Em6",
		g.Name(Chord{0, 3, Maj}): "E♭", ab.Name(Chord{0, 1, Maj}.Up(12)): "D♭",
	} {
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestSheet(t *testing.T) {
	chords := []Chord{{0, 9, Min}, {7.25, 5, Maj}, {125.5, 0, Silent}}
	for instrument, want := range map[Instrument]string{
		"":      "Key: A minor\nKey and chords are estimates. Check them by ear.\n\n  0:00.0  Am\n  0:07.2  F\n  2:05.5  –\n",
		"capo5": "Key: E minor\nWritten for a guitar with a capo on fret 5. The song sounds in A minor.\nKey and chords are estimates. Check them by ear.\n\n  0:00.0  Em\n  0:07.2  C\n  2:05.5  –\n",
	} {
		if got := (Song{Key: Key{9, true}, Chords: chords}).Sheet(instrument); got != want {
			t.Errorf("%s: got %q, want %q", instrument, got, want)
		}
	}
}

func TestSheetWithSections(t *testing.T) {
	chords := []Chord{{0, 9, Min}, {7.25, 5, Maj}, {20, 0, Maj}}
	// The verse starts with the F, the choruses in the middle of the C.
	sections := []Section{{0, Intro}, {7.5, Verse}, {24, Chorus}, {30, Chorus}}
	want := "Key: A minor\nKey, chords and sections are estimates. Check them by ear.\n\nIntro\n  0:00.0  Am\n\nVerse\n  0:07.2  F\n  0:20.0  C\n\nChorus a\n  0:24.0  C\n\nChorus b\n  0:30.0  C\n"
	if got := (Song{Key: Key{9, true}, Chords: chords, Sections: sections}).Sheet(""); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// The same examples as in internal/web/jstest/music.test.mjs.
func TestSectionNames(t *testing.T) {
	for kinds, want := range map[string]string{
		"": "", "intro verse chorus outro": "Intro, Verse, Chorus, Outro",
		"verse chorus verse chorus chorus": "Verse 1, Chorus 1, Verse 2, Chorus 2a, Chorus 2b",
		"intro intro verse verse verse":    "Intro a, Intro b, Verse a, Verse b, Verse c",
		"part part part":                   "Part 1, Part 2, Part 3",
		"instrumental bridge instrumental": "Instrumental 1, Bridge, Instrumental 2",
		strings.Repeat("outro ", 28):       "Outro a, Outro b, Outro c, Outro d, Outro e, Outro f, Outro g, Outro h, Outro i, Outro j, Outro k, Outro l, Outro m, Outro n, Outro o, Outro p, Outro q, Outro r, Outro s, Outro t, Outro u, Outro v, Outro w, Outro x, Outro y, Outro z, Outro aa, Outro ab",
	} {
		var sections []Section
		for i, kind := range strings.Fields(kinds) {
			sections = append(sections, Section{float64(i), kind})
			if !sections[i].Valid() {
				t.Errorf("%s is unknown", kind)
			}
		}
		if got := strings.Join(SectionNames(sections), ", "); got != want {
			t.Errorf("%s: got %q, want %q", kinds, got, want)
		}
	}
	if (Section{0, "<b>"}).Valid() || (Section{}).Valid() {
		t.Error("accepted unknown sections")
	}
}

// The same examples as in internal/web/jstest/music.test.mjs.
func TestInstruments(t *testing.T) {
	a, fsharp := Key{9, false}, Chord{0, 6, Min}
	for instrument, want := range map[Instrument]string{
		"": "A major F♯m", "capo2": "G major Em", "capo11": "B♭ major Gm", "bb": "B major G♯m", "eb": "F♯ major D♯m", "f": "E major C♯m",
	} {
		written := instrument.Written()
		if got := fmt.Sprint(a.Up(written), " ", a.Up(written).Name(fsharp.Up(written))); got != want || !instrument.Valid() {
			t.Errorf("%s: got %q, want %q", instrument, got, want)
		}
	}
	for _, unknown := range []Instrument{"capo", "capo0", "capo12", "capo-1", "capo+1", "capo01", "Bb", "2", "<b>"} {
		if unknown.Valid() || unknown.Written() != 0 {
			t.Errorf("%q was accepted", unknown)
		}
	}
}

func TestValid(t *testing.T) {
	for chord, want := range map[Chord]bool{{0, 0, Maj}: true, {0, 11, Silent}: true, {0, 12, Maj}: false, {0, -1, Min}: false, {0, 3, "<b>"}: false, {0, 3, ""}: false} {
		if chord.Valid() != want {
			t.Errorf("%+v: got %v", chord, !want)
		}
	}
	if (Key{Root: 12}).Valid() || (Key{Root: -1}).Valid() || !(Key{Root: 11, Minor: true}).Valid() {
		t.Error("wrong about keys")
	}
}
