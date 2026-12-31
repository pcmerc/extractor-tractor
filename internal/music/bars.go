package music

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode/utf8"
)

// Bars says where the bars of a song begin.
type Bars struct {
	// Beats is how many most bars have.
	Beats int `json:"beats"`
	// Starts are the beats that bars start on, as indexes into the beats of the song.
	Starts []int `json:"starts"`
}

// Valid reports whether the bars fit a song with so many beats.
func (b Bars) Valid(beats int) bool {
	if b.Beats < 2 || b.Beats > 12 || len(b.Starts) == 0 {
		return false
	}
	last := -1
	for _, start := range b.Starts {
		if start <= last || start >= beats {
			return false
		}
		last = start
	}
	return true
}

// near is how close to a beat a chord has to start, in beats, to start on it.
const near = 0.3

// chart writes the chords bar by bar, four bars to a line, with a new line for every
// section. What comes before the first bar is left out if nothing is played there.
// static/assets/bars.js does the same for the player.
func (s Song) chart(shown Key, written int) string {
	if s.Bars == nil || !s.Bars.Valid(len(s.Beats)) || len(s.Beats) < 2 {
		return ""
	}
	starts := make([]float64, len(s.Chords))
	for i, chord := range s.Chords {
		starts[i] = beatOf(s.Beats, chord.Start)
	}
	lines, number := s.Bars.Starts, 1
	if lines[0] > 0 {
		lines, number = append([]int{0}, lines...), 0
	}
	names := map[int]string{} // by the bar that a section starts with
	for i, name := range SectionNames(s.Sections) {
		bar := 0
		for j, line := range lines {
			if math.Abs(s.Beats[line]-s.Sections[i].Start) < math.Abs(s.Beats[lines[bar]]-s.Sections[i].Start) {
				bar = j
			}
		}
		if s.Sections[i].Start < s.Beats[0] {
			bar = 0
		}
		if names[bar] == "" {
			names[bar] = name
		}
	}

	var bars []string
	width := 0
	for i, line := range lines {
		end := len(s.Beats)
		if i+1 < len(lines) {
			end = lines[i+1]
		}
		bar := ""
		for j, chord := range s.Chords {
			next := math.Inf(1)
			if j+1 < len(s.Chords) {
				next = starts[j+1]
			}
			// Those that start in this bar, and the one that goes on from the bar before.
			if starts[j] < float64(end) && next > max(starts[j], float64(line)) {
				bar += shown.Name(chord.Up(written)) + " "
			}
		}
		bars = append(bars, bar)
		width = max(width, utf8.RuneCountInString(bar))
	}

	var b strings.Builder
	fmt.Fprintf(&b, "\nBar by bar, with %d beats in most bars:\n", s.Bars.Beats)
	inLine := 0
	for i, bar := range bars {
		if names[i] != "" || inLine == 4 || i == 0 || number == 0 && i == 1 {
			if i > 0 {
				b.WriteString("|\n")
			}
			if names[i] != "" {
				fmt.Fprintf(&b, "\n%s\n", names[i])
			}
			if i+number == 0 {
				b.WriteString("     ")
			} else {
				fmt.Fprintf(&b, "%4d ", i+number)
			}
			inLine = 0
		}
		fmt.Fprintf(&b, "| %s%s", bar, strings.Repeat(" ", width-utf8.RuneCountInString(bar)))
		inLine++
	}
	b.WriteString("|\n")
	return b.String()
}

// beatOf returns the beat that a time is closest to, or the middle between two.
func beatOf(beats []float64, time float64) float64 {
	next, _ := slices.BinarySearch(beats, time)
	next = min(max(next, 1), len(beats)-1)
	place := float64(next-1) + (time-beats[next-1])/(beats[next]-beats[next-1])
	if whole := math.Round(place); math.Abs(place-whole) <= near {
		return whole
	}
	return math.Floor(place) + 0.5
}
