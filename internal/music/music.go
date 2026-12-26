// Package music names keys and chords the way musicians write them.
package music

import (
	"fmt"
	"slices"
	"strings"
)

// Key is a major or minor key. Root counts semitones up from C, from 0 to 11.
type Key struct {
	Root  int  `json:"root"`
	Minor bool `json:"minor"`
}

// Chord is played from Start, in seconds, until the next one starts.
type Chord struct {
	Start float64 `json:"start"`
	Root  int     `json:"root"`
	Kind  string  `json:"kind"`
}

// Kinds of chords. The engine finds the first five; people can choose more.
const (
	Maj    = "maj"
	Min    = "min"
	Seven  = "7"
	Min7   = "min7"
	Maj7   = "maj7"
	Silent = "none" // nobody plays
)

var suffixes = map[string]string{
	Maj: "", Min: "m", Seven: "7", Min7: "m7", Maj7: "maj7",
	"5": "5", "6": "6", "min6": "m6", "9": "9", "add9": "add9", "sus2": "sus2", "sus4": "sus4",
	"dim": "dim", "dim7": "dim7", "min7b5": "m7♭5", "aug": "aug",
}

// Valid reports whether the key exists.
func (k Key) Valid() bool { return k.Root >= 0 && k.Root < 12 }

// Valid reports whether the chord is of a known kind.
func (c Chord) Valid() bool {
	_, known := suffixes[c.Kind]
	return c.Root >= 0 && c.Root < 12 && (known || c.Kind == Silent)
}

// Up moves the key by a number of semitones, which may be negative.
func (k Key) Up(semitones int) Key { return Key{up(k.Root, semitones), k.Minor} }

// Up moves the chord by a number of semitones, which may be negative.
func (c Chord) Up(semitones int) Chord { return Chord{c.Start, up(c.Root, semitones), c.Kind} }

func up(root, semitones int) int { return ((root+semitones)%12 + 12) % 12 }

func (k Key) String() string {
	if k.Minor {
		return k.note(k.Root) + " minor"
	}
	return k.note(k.Root) + " major"
}

// Name writes a chord as in a song in this key, or "–" for silence.
func (k Key) Name(c Chord) string {
	if c.Kind == Silent {
		return "–"
	}
	return k.note(c.Root) + suffixes[c.Kind]
}

// Sheet lists the chords of a song with their times, as plain text.
func Sheet(key Key, chords []Chord) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Key: %s\nKey and chords are estimates. Check them by ear.\n\n", key)
	for _, chord := range chords {
		fmt.Fprintf(&b, "%3d:%04.1f  %s\n", int(chord.Start)/60, chord.Start-float64(int(chord.Start)/60*60), key.Name(chord))
	}
	return b.String()
}

var (
	sharps = []string{"C", "C♯", "D", "D♯", "E", "F", "F♯", "G", "G♯", "A", "A♯", "B"}
	flats  = []string{"C", "D♭", "D", "E♭", "E", "F", "G♭", "G", "A♭", "A", "B♭", "B"}
)

// note chooses between sharps and flats. static/assets/music.js does the same.
func (k Key) note(root int) string {
	major := k.Root // the major key with the same notes
	if k.Minor {
		major = up(k.Root, 3)
	}
	degree := up(root, -major)
	inKey := slices.Contains([]int{0, 2, 4, 5, 7, 9, 11}, degree)
	hasSharps := slices.Contains([]int{7, 2, 9, 4, 11, 6}, major)
	// Outside the key, lowered notes are the usual ones, except for the fourth.
	if inKey && hasSharps || degree == 6 {
		return sharps[root]
	}
	return flats[root]
}
