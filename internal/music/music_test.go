package music

import (
	"fmt"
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
	got := Sheet(Key{9, true}, []Chord{{0, 9, Min}, {7.25, 5, Maj}, {125.5, 0, Silent}})
	want := "Key: A minor\nKey and chords are estimates. Check them by ear.\n\n  0:00.0  Am\n  0:07.2  F\n  2:05.5  –\n"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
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
