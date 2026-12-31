package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"

	"github.com/pcmerc/extractor-tractor/internal/engine"
	"github.com/pcmerc/extractor-tractor/internal/httpx"
	"github.com/pcmerc/extractor-tractor/internal/music"
	"github.com/pcmerc/extractor-tractor/internal/store"
)

// practice is how the owner of a song last practised it. It is kept here rather
// than in the browser so that it is the same on all their devices.
type practice struct {
	Player   *playerSettings `json:"player,omitempty"`
	Sections []section       `json:"sections,omitempty"`
}

type section struct {
	Name  string  `json:"name"`
	Start float64 `json:"start"`
	End   float64 `json:"end"`
}

type playerSettings struct {
	Tracks    []trackSettings `json:"tracks"`
	Rate      float64         `json:"rate"`
	Semitones int             `json:"semitones"`
	Cents     int             `json:"cents"` // to correct the tuning of the recording
	Loop      *span           `json:"loop"`
	LoopOn    bool            `json:"loopOn"`
	Free      bool            `json:"free"`     // loops don't have to be on the beat
	OnBar     bool            `json:"onBar"`    // loops start and end with a bar
	LoopStep  int             `json:"loopStep"` // how many beats a loop moves, or 0 for the usual number
	LoopBars  int             `json:"loopBars"` // the same in bars, for loops that start with one
	Beats     int             `json:"beats"`    // of the count-in
	BPM       float64         `json:"bpm"`
	Tapped    *float64        `json:"tapped"` // when the user tapped a beat
	Bars      *barSettings    `json:"bars"`
	Metronome bool            `json:"metronome"`
	Click     float64         `json:"click"` // loudness of the clicks
	Trainer   trainer         `json:"trainer"`
	// Instrument is the one that the chords are written for.
	Instrument music.Instrument `json:"instrument"`
	// Split says how the guitar track is shown: empty for whole, or one of the
	// names below.
	Split string `json:"split"`
	// Diagrams names what the chords are shown for: empty for nothing, or one of the
	// names below.
	Diagrams string `json:"diagrams"`
}

// barSettings says how the user corrected the bars.
type barSettings struct {
	Count int       `json:"count"` // beats in a bar, or 0 for as many as were estimated
	Ones  []float64 `json:"ones"`  // times at which a bar starts, in order
	Whole bool      `json:"whole"` // the first of them also counts for what comes before it
}

func (b barSettings) corrected() bool { return b.Count != 0 || len(b.Ones) > 0 }

func (b barSettings) valid(seconds float64) bool {
	last := -1.0
	for _, one := range b.Ones {
		if !between(one, 0, seconds+0.1) || one <= last {
			return false
		}
		last = one
	}
	return (b.Count == 0 || b.Count >= 2 && b.Count <= 8) && len(b.Ones) <= maxOnes
}

var diagrams = []string{"", "guitar", "ukulele", "piano"}

const (
	splitSides = "sides" // what sounds in the middle and at the sides
	splitLead  = "lead"  // lead and rhythm
)

type trackSettings struct {
	Name   string  `json:"name"`
	Mute   bool    `json:"mute"`
	Solo   bool    `json:"solo"`
	Volume float64 `json:"volume"`
}

type span struct {
	Start float64 `json:"start"`
	End   float64 `json:"end"`
}

// trainer speeds a loop up from one speed to another, by a step every so many
// passes.
type trainer struct {
	From  float64 `json:"from"`
	To    float64 `json:"to"`
	Step  float64 `json:"step"`
	Every int     `json:"every"`
}

const (
	maxSections    = 50
	maxSectionName = 60
	minSpan        = 0.25 // seconds
	maxCents       = 50
	maxOnes        = 50
)

var errPractice = errors.New("practice settings out of range")

func between(value, low, high float64) bool { return value >= low && value <= high }

// Rounding in the browser may put the end of a song a little late.
func (s span) valid(seconds float64) bool {
	return s.Start >= 0 && s.End-s.Start >= minSpan-1e-6 && s.End <= seconds+0.1
}

func (p *playerSettings) check(job store.Job) error {
	tracks := slices.Concat(job.Result.Stems, parts(job))
	ok := len(p.Tracks) <= len(tracks) && (p.Split == "" || p.Split == splitSides || p.Split == splitLead) && between(p.Rate, 0.5, 1.5) && p.Semitones >= -12 && p.Semitones <= 12 && p.Cents >= -maxCents && p.Cents <= maxCents &&
		(p.Loop == nil || p.Loop.valid(job.Result.Seconds)) && (p.Loop != nil || !p.LoopOn) &&
		p.LoopStep >= 0 && p.LoopStep <= 16 && p.LoopBars >= 0 && p.LoopBars <= 16 && !(p.Free && p.OnBar) &&
		(p.Bars == nil || p.Bars.valid(job.Result.Seconds)) && slices.Contains(diagrams, p.Diagrams) && p.Beats >= 0 && p.Beats <= 8 && (p.BPM == 0 || between(p.BPM, 30, 300)) &&
		(p.Tapped == nil || between(*p.Tapped, 0, job.Result.Seconds+0.1)) && between(p.Click, 0, 1) &&
		between(p.Trainer.From, 0.5, 1.5) && between(p.Trainer.To, 0.5, 1.5) && between(p.Trainer.Step, 0.01, 0.5) &&
		p.Trainer.Every >= 1 && p.Trainer.Every <= 20 && p.Instrument.Valid()
	for _, track := range p.Tracks {
		known := slices.ContainsFunc(tracks, func(stem engine.Stem) bool { return stem.Name == track.Name })
		ok = ok && known && between(track.Volume, 0, 1)
	}
	if !ok {
		return errPractice
	}
	return nil
}

func (s *Server) practice(r *http.Request, job store.Job) (*practice, error) {
	player, sections, err := s.store.Practice(r.Context(), job.UserID, job.ID)
	if err != nil || player == "" && sections == "" {
		return nil, err
	}
	var saved practice
	if player != "" {
		err = json.Unmarshal([]byte(player), &saved.Player)
	}
	if sections != "" {
		err = errors.Join(err, json.Unmarshal([]byte(sections), &saved.Sections))
	}
	return &saved, err
}

// patchPractice saves the settings, the sections or both; what is missing stays
// as it is. Only values that were understood and checked are stored, never the
// text that the browser sent.
func (s *Server) patchPractice(w http.ResponseWriter, r *http.Request, user store.User) {
	job, _, ok := s.done(w, r, s.ownJob)
	if !ok {
		return
	}
	var body struct {
		Player   *playerSettings `json:"player"`
		Sections *[]section      `json:"sections"`
	}
	if err := httpx.ReadJSON(w, r, &body); err != nil {
		badRequest(w, "That request could not be read.")
		return
	}
	var player, sections string
	if body.Player != nil {
		if err := body.Player.check(job); err != nil {
			badRequest(w, "Those settings can't be saved.")
			return
		}
		data, err := json.Marshal(body.Player)
		if err != nil {
			internal(w, r, err)
			return
		}
		player = string(data)
	}
	if body.Sections != nil {
		list := *body.Sections
		if len(list) > maxSections {
			badRequest(w, "A song can have up to 50 sections.")
			return
		}
		for i := range list {
			list[i].Name = cleanText(list[i].Name, maxSectionName)
			if list[i].Name == "" {
				badRequest(w, "Give the section a name.")
				return
			}
			if !(span{list[i].Start, list[i].End}).valid(job.Result.Seconds) {
				badRequest(w, "That section can't be saved.")
				return
			}
		}
		data, err := json.Marshal(append([]section{}, list...)) // never "null"
		if err != nil {
			internal(w, r, err)
			return
		}
		sections = string(data)
	}
	if err := s.store.SavePractice(r.Context(), user.ID, job.ID, player, sections); err != nil && !errors.Is(err, store.ErrNotFound) {
		internal(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
