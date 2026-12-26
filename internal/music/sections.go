package music

import (
	"fmt"
	"slices"
)

// Section is a part of a song, from Start, in seconds, until the next one starts.
type Section struct {
	Start float64 `json:"start"`
	Kind  string  `json:"kind"`
}

// Kinds of sections. Part is for songs without a voice, where nothing tells a
// verse from a chorus.
const (
	Intro        = "intro"
	Verse        = "verse"
	Chorus       = "chorus"
	Bridge       = "bridge"
	Instrumental = "instrumental"
	Outro        = "outro"
	Part         = "part"
)

var titles = map[string]string{
	Intro: "Intro", Verse: "Verse", Chorus: "Chorus", Bridge: "Bridge", Instrumental: "Instrumental", Outro: "Outro", Part: "Part",
}

// Valid reports whether the section is of a known kind.
func (s Section) Valid() bool { return titles[s.Kind] != "" }

// SectionNames numbers sections of the same kind: "Verse 1", "Chorus", "Verse 2".
// Neighbours of the same kind belong together: "Verse 1a", "Verse 1b". Parts just
// count up. static/assets/music.js does the same.
func SectionNames(sections []Section) []string {
	// Runs of neighbours of one kind: how many there are, and how long each is.
	runs := map[string][]int{}
	last := ""
	for _, s := range sections {
		if s.Kind != last || s.Kind == Part {
			runs[s.Kind] = append(runs[s.Kind], 0)
		}
		runs[s.Kind][len(runs[s.Kind])-1]++
		last = s.Kind
	}
	names := make([]string, 0, len(sections))
	seen := map[string]int{}
	for len(names) < len(sections) {
		kind := sections[len(names)].Kind
		length := runs[kind][seen[kind]]
		seen[kind]++
		for i := range length {
			name := titles[kind]
			if len(runs[kind]) > 1 {
				name += fmt.Sprintf(" %d", seen[kind])
			} else if length > 1 {
				name += " "
			}
			if length > 1 {
				name += letters(i)
			}
			names = append(names, name)
		}
	}
	return names
}

// letters counts a, b, ..., z, aa, ab, ...
func letters(i int) string {
	var s []byte
	for i++; i > 0; i = (i - 1) / 26 {
		s = append(s, byte('a'+(i-1)%26))
	}
	slices.Reverse(s)
	return string(s)
}
