// Package engine separates songs into stems, either on this machine or on a
// remote one. The command line and the web server both use it through Backend.
package engine

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/pcmerc/extractor-tractor/internal/catalog"
	"github.com/pcmerc/extractor-tractor/internal/media"
	"github.com/pcmerc/extractor-tractor/internal/music"
)

// Backend turns one audio file into stems.
type Backend interface {
	// Separate writes one file per stem and format into req.OutDir, named
	// "<stem>.<ext>", and the same for the parts in the result. Failures are of
	// type *Error, or the context's error.
	Separate(ctx context.Context, req Request, progress func(Progress)) (Result, error)
	// Update looks again at a song that was separated before, and writes only the
	// parts in the result into req.OutDir.
	Update(ctx context.Context, req UpdateRequest, progress func(Progress)) (Result, error)
	// Check reports whether the backend is ready to work.
	Check(ctx context.Context) error
}

// Request is one song to separate.
type Request struct {
	Input       string // path of an untrusted audio file
	OutDir      string // existing directory
	Model       catalog.Model
	Formats     []media.Format
	MaxDuration time.Duration
}

// UpdateRequest is a song that was separated before, perhaps by an older engine.
type UpdateRequest struct {
	Tracks      map[string]string // the path of every stem of the model
	OutDir      string            // existing directory
	Model       catalog.Model
	Formats     []media.Format
	MaxDuration time.Duration
}

// Progress is a step on the way. Fraction runs from 0 to 1 within a stage.
type Progress struct {
	Stage    string  `json:"stage"`
	Fraction float64 `json:"fraction"`
}

// Stages, in order.
const (
	StageSending    = "sending" // remote backends only
	StageDecoding   = "decoding"
	StageLoading    = "loading"
	StageSeparating = "separating"
	StageAnalysing  = "analysing"
	StageEncoding   = "encoding"
	StageReceiving  = "receiving" // remote backends only
)

// Analysis is the version of what this engine finds out about a song once it is
// separated. It goes up when there is something new, so that older songs can be
// updated.
const Analysis = 2

// Result describes the separated song.
type Result struct {
	// Analysis is the version of the engine's. Older ones send none.
	Analysis int `json:"analysis,omitempty"`

	Seconds float64 `json:"seconds"`
	Stems   []Stem  `json:"stems"`
	// BPM and FirstBeat (in seconds) are zero when no clear pulse was found.
	BPM       float64 `json:"bpm"`
	FirstBeat float64 `json:"first_beat"`
	// Beats are the times of all beats, in order. Older engines send none.
	Beats []float64 `json:"beats,omitempty"`
	// Bars says on which of them bars start, as an estimate. It is nil when there are
	// too few, or the engine is an older one.
	Bars *music.Bars `json:"bars,omitempty"`
	// Key is nil and Chords is empty when there was no harmony to be found, or
	// the engine is an older one. Both are estimates.
	Key    *music.Key    `json:"key,omitempty"`
	Chords []music.Chord `json:"chords,omitempty"`
	// Sections are an estimate too, and cover the whole song. There are none when
	// the song is short, or the engine is an older one.
	Sections []music.Section `json:"sections,omitempty"`
	// Parts are what sounds in the middle and at the sides of the guitar track.
	// They come together or not at all, and then Unsplit says why. It is empty
	// for models without a guitar track, and for older engines.
	Parts   []Stem `json:"parts,omitempty"`
	Unsplit string `json:"unsplit,omitempty"`
	// Tuning is how far the recording is from A = 440 Hz, in cents: above zero it is
	// sharp. It is nil when the notes don't tell, or the engine is an older one.
	Tuning *int `json:"tuning,omitempty"`
}

// OutOfTune is how many cents off a recording has to be before anybody notices.
const OutOfTune = 5

// Names of the parts of the guitar track.
const (
	GuitarMiddle = "guitar-middle"
	GuitarSides  = "guitar-sides"
	// These come from elsewhere: see package musicai.
	GuitarLead   = "guitar-lead"
	GuitarRhythm = "guitar-rhythm"
)

// Reasons for Result.Unsplit.
const (
	UnsplitAbsent = "absent" // the song has hardly any guitar
	UnsplitNarrow = "narrow" // all of it sounds from the same place
)

// Plain is a model that does nothing: its only stem is the whole recording,
// which gets converted to the wanted formats. Users can't choose it.
var Plain = catalog.Model{ID: "plain", Stems: []string{"track"}}

func findModel(id string) (catalog.Model, bool) {
	if id == Plain.ID {
		return Plain, true
	}
	return catalog.Find(id)
}

// tracks lists what an engine writes: the stems and the parts.
func (r Result) tracks(model catalog.Model) []string {
	names := slices.Clone(model.Stems)
	for _, part := range r.Parts {
		names = append(names, part.Name)
	}
	return names
}

// maxSections is far more than any song has.
const maxSections = 1000

// maxResult limits how much is read from another process or machine for one
// result, in bytes. The beats and chords of an hour take about 200 KB.
const maxResult = 1 << 20

// Stem describes one separated instrument.
type Stem struct {
	Name string `json:"name"`
	// LevelDB is its loudness relative to the whole mix. Very low values mean
	// that the instrument is probably not in the song.
	LevelDB float64 `json:"level_db"`
}

// validate checks a result that came from another process or machine.
func (r Result) validate(model catalog.Model) error {
	finite := func(v, low, high float64) bool { return !math.IsNaN(v) && v >= low && v <= high }
	if len(r.Stems) != len(model.Stems) {
		return fmt.Errorf("got %d stems, want %d", len(r.Stems), len(model.Stems))
	}
	seen := map[string]bool{}
	for _, stem := range r.Stems {
		if !model.HasStem(stem.Name) || seen[stem.Name] || !finite(stem.LevelDB, -200, 200) {
			return errors.New("unexpected stem in result")
		}
		seen[stem.Name] = true
	}
	if !finite(r.Seconds, 0, 86400) || !finite(r.BPM, 0, 1000) || !finite(r.FirstBeat, 0, 60) {
		return errors.New("result out of range")
	}
	last := -1.0
	for _, beat := range r.Beats {
		if !finite(beat, 0, 86400) || beat <= last {
			return errors.New("beats out of order")
		}
		last = beat
	}
	if r.Bars != nil && !r.Bars.Valid(len(r.Beats)) {
		return errors.New("unexpected bars in result")
	}
	if r.Key != nil && !r.Key.Valid() {
		return errors.New("unknown key")
	}
	last = -1
	for _, chord := range r.Chords {
		if !chord.Valid() || !finite(chord.Start, 0, 86400) || chord.Start <= last {
			return errors.New("unexpected chord in result")
		}
		last = chord.Start
	}
	if n := len(r.Parts); n > 0 && (n != 2 || !model.HasStem("guitar") || r.Unsplit != "" || r.Parts[0].Name != GuitarMiddle || r.Parts[1].Name != GuitarSides ||
		!finite(r.Parts[0].LevelDB, -200, 200) || !finite(r.Parts[1].LevelDB, -200, 200)) {
		return errors.New("unexpected parts in result")
	}
	switch r.Unsplit {
	case "", UnsplitAbsent, UnsplitNarrow:
	default:
		return errors.New("unexpected reason in result")
	}
	if r.Analysis < 0 || r.Analysis > 1000 {
		return errors.New("version out of range")
	}
	if r.Tuning != nil && (*r.Tuning < -50 || *r.Tuning > 50) {
		return errors.New("tuning out of range")
	}
	if len(r.Sections) > maxSections {
		return errors.New("too many sections in result")
	}
	last = -1
	for _, section := range r.Sections {
		if !section.Valid() || !finite(section.Start, 0, 86400) || section.Start <= last {
			return errors.New("unexpected section in result")
		}
		last = section.Start
	}
	return nil
}

// Error is a failure with a stable code. The message is safe to show to anyone;
// the cause may hold paths and tool output, and is for logs.
type Error struct {
	Code  string
	Cause error
}

// Codes for Error.
const (
	CodeUnsupported = "unsupported"
	CodeNoAudio     = "no_audio"
	CodeTooLong     = "too_long"
	CodeTooShort    = "too_short"
	CodeMemory      = "out_of_memory"
	CodeTimeout     = "timeout"
	CodeNotReady    = "not_ready"
	CodeBusy        = "busy"
	CodeUnreachable = "unreachable"
	CodeInterrupted = "interrupted"
	CodeOutdated    = "outdated"
	CodeFailed      = "failed"
)

var messages = map[string]string{
	CodeUnsupported: "That file type isn't supported. Use MP3, WAV, FLAC, M4A, OGG or AIFF.",
	CodeNoAudio:     "No playable audio was found in that file. It may be damaged or protected.",
	CodeTooLong:     "That recording is longer than this engine accepts.",
	CodeTooShort:    "That recording is too short to separate.",
	CodeMemory:      "The engine ran out of memory. Try a shorter recording.",
	CodeTimeout:     "Separation took too long and was stopped.",
	CodeNotReady:    "The separation engine isn't set up yet.",
	CodeBusy:        "The separation engine is busy. Try again soon.",
	CodeUnreachable: "The separation engine can't be reached.",
	CodeInterrupted: "The separation engine was restarted before it was done. Try again.",
	CodeOutdated:    "The separation engine is an older version, which can't do that yet.",
	CodeFailed:      "Something went wrong while separating that recording.",
}

// Passing says whether an error is about the engine's situation and not about the
// song, so that it's worth trying again later.
func Passing(code string) bool {
	return code == CodeUnreachable || code == CodeBusy || code == CodeInterrupted
}

// Message returns text for users. Unknown codes get the general message.
func Message(code string) string {
	if message, ok := messages[code]; ok {
		return message
	}
	return messages[CodeFailed]
}

func (e *Error) Error() string {
	if e.Cause == nil {
		return Message(e.Code)
	}
	return fmt.Sprintf("%s (%v)", Message(e.Code), e.Cause)
}

func (e *Error) Unwrap() error { return e.Cause }

// Code returns the code for any error from a Backend.
func Code(err error) string {
	var known *Error
	if errors.As(err, &known) {
		if _, ok := messages[known.Code]; ok {
			return known.Code
		}
	}
	return CodeFailed
}

func fail(code string, format string, args ...any) error {
	return &Error{Code: code, Cause: fmt.Errorf(format, args...)}
}
