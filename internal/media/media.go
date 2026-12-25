// Package media reads and writes audio files by running ffmpeg in a sandbox.
package media

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/pcmerc/extractor-tractor/internal/sandbox"
)

// Raw audio passed between the stages is interleaved little-endian 32-bit float
// at this rate, which is what the separation models expect.
const (
	SampleRate     = 44100
	Channels       = 2
	bytesPerFrame  = Channels * 4
	bytesPerSecond = SampleRate * bytesPerFrame
)

var (
	ErrUnsupported = errors.New("unsupported or unrecognised audio format")
	ErrNoAudio     = errors.New("no playable audio found in the file")
	ErrTooLong     = errors.New("the recording is too long")
	ErrTooShort    = errors.New("the recording is too short")
)

// MinDuration is the shortest recording worth separating.
const MinDuration = 2 * time.Second

// ffmpeg supports hundreds of formats, and some of them (playlists, subtitles,
// scripts) can open other files or URLs. We decide the format ourselves from the
// file's first bytes and then allow ffmpeg nothing else.
const (
	allowedCodecs = "mp3,mp3float,aac,aac_fixed,alac,flac,vorbis,libvorbis,opus,libopus," +
		"pcm_u8,pcm_s8,pcm_s16le,pcm_s16be,pcm_s24le,pcm_s24be,pcm_s32le,pcm_s32be,pcm_f32le,pcm_f32be,pcm_f64le,pcm_f64be"
	maxMemory = 2 << 30
)

// SniffLen is how many leading bytes Sniff wants to see.
const SniffLen = 16

// Sniff identifies the container format from the start of a file and returns
// the name of the ffmpeg demuxer for it.
func Sniff(head []byte) (string, error) {
	at := func(offset int, magic string) bool {
		return len(head) >= offset+len(magic) && string(head[offset:offset+len(magic)]) == magic
	}
	switch {
	case at(0, "fLaC"):
		return "flac", nil
	case at(0, "RIFF") && at(8, "WAVE"), at(0, "RF64") && at(8, "WAVE"):
		return "wav", nil
	case at(0, "OggS"):
		return "ogg", nil
	case at(4, "ftyp"):
		return "mov", nil
	case at(0, "FORM") && (at(8, "AIFF") || at(8, "AIFC")):
		return "aiff", nil
	case at(0, "ID3"):
		return "mp3", nil
	case len(head) >= 2 && head[0] == 0xFF && head[1]&0xF6 == 0xF0:
		return "aac", nil
	case len(head) >= 2 && head[0] == 0xFF && head[1]&0xE0 == 0xE0 && head[1]&0x06 != 0:
		return "mp3", nil
	}
	return "", ErrUnsupported
}

// Tools holds the resolved helper program.
type Tools struct{ ffmpeg string }

// Find locates ffmpeg.
func Find() (Tools, error) {
	ffmpeg, err := sandbox.LookPath("ffmpeg")
	return Tools{ffmpeg}, err
}

// inputFlags confine the demuxer to one known format and to local files.
func inputFlags(format string) []string {
	return []string{
		"-protocol_whitelist", "file", "-format_whitelist", format, "-codec_whitelist", allowedCodecs,
		"-f", format,
	}
}

// common starts every ffmpeg command. One thread per step is plenty for audio;
// by default ffmpeg would start more on machines with more processors and could
// then run into the memory limit.
func common() []string {
	return []string{"-nostdin", "-v", "error", "-y", "-filter_threads", "1", "-filter_complex_threads", "1"}
}

// Decode turns an untrusted audio file into raw samples at dst, whose directory
// is the only place ffmpeg can write. It returns the length of the recording.
func (t Tools) Decode(ctx context.Context, src, dst string, maxDuration time.Duration) (time.Duration, error) {
	format, err := sniffFile(src)
	if err != nil {
		return 0, err
	}
	// Headers can lie about the length, so decode slightly more than the limit
	// and look at how much came out.
	limit := maxDuration + 2*time.Second
	spec := sandbox.Spec{
		Path: t.ffmpeg, Dir: filepath.Dir(dst), ReadOnly: []string{src},
		Timeout: 5 * time.Minute, MaxFileSize: size(limit) + 1<<20, MaxMemory: maxMemory,
		Args: slices.Concat(common(), inputFlags(format), []string{
			"-threads", "1", "-t", seconds(limit), "-i", src,
			"-map", "0:a:0", "-vn", "-sn", "-dn", "-map_metadata", "-1",
			"-ac", strconv.Itoa(Channels), "-ar", strconv.Itoa(SampleRate), "-f", "f32le", dst,
		}),
	}
	if _, err := sandbox.Run(ctx, spec); err != nil {
		return 0, unreadable(ctx, err)
	}
	info, err := os.Stat(dst)
	if err != nil {
		return 0, ErrNoAudio
	}
	duration := time.Duration(float64(info.Size()) / bytesPerSecond * float64(time.Second))
	switch {
	case duration > maxDuration+time.Second:
		return 0, ErrTooLong
	case duration < MinDuration:
		return 0, ErrTooShort
	}
	return duration, nil
}

// unreadable keeps cancellation as it is and reports everything else as a bad
// file, with ffmpeg's own words attached for the log.
func unreadable(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return fmt.Errorf("%w (%v)", ErrNoAudio, err)
}

func sniffFile(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	head := make([]byte, SniffLen)
	n, err := io.ReadFull(file, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		return "", ErrUnsupported
	}
	return Sniff(head[:n])
}

// Format is an output file format.
type Format struct {
	Name, Ext, ContentType string

	filter string // applied last, before the encoder
	args   []string
}

// The dither keeps quiet passages clean when 32-bit samples become 16-bit.
const to16bit = "aresample=osf=s16:dither_method=triangular"

var formats = []Format{
	{"flac", "flac", "audio/flac", to16bit, []string{"-c:a", "flac", "-f", "flac"}},
	{"wav", "wav", "audio/wav", to16bit, []string{"-c:a", "pcm_s16le", "-f", "wav"}},
	{"mp3", "mp3", "audio/mpeg", "anull", []string{"-c:a", "libmp3lame", "-b:a", "256k", "-f", "mp3"}},
}

// FindFormat looks up an output format by name.
func FindFormat(name string) (Format, bool) {
	i := slices.IndexFunc(formats, func(f Format) bool { return f.Name == name })
	if i < 0 {
		return Format{}, false
	}
	return formats[i], true
}

// Encode writes raw samples from src to dst.
func (t Tools) Encode(ctx context.Context, src, dst string, format Format) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	_, err = sandbox.Run(ctx, sandbox.Spec{
		Path: t.ffmpeg, Dir: filepath.Dir(dst), ReadOnly: []string{src},
		Timeout: 10 * time.Minute, MaxFileSize: uint64(info.Size()) + 1<<20, MaxMemory: maxMemory,
		Args: slices.Concat(common(), []string{
			"-protocol_whitelist", "file",
			"-f", "f32le", "-ar", strconv.Itoa(SampleRate), "-ac", strconv.Itoa(Channels), "-i", src,
			"-af", format.filter,
		}, format.args, []string{dst}),
	})
	return err
}

// MixOptions describe a backing track.
type MixOptions struct {
	Speed     float64 // 1 is the original speed; pitch is kept
	Semitones float64
	Format    Format
}

// Mix adds stems together, optionally changing speed and key.
func (t Tools) Mix(ctx context.Context, stems []string, dst string, opts MixOptions) error {
	if len(stems) == 0 {
		return errors.New("nothing left to mix: every stem is muted")
	}
	args := append(common(), "-protocol_whitelist", "file")
	var total int64
	for _, stem := range stems {
		format, err := sniffFile(stem)
		if err != nil {
			return fmt.Errorf("%s: %w", stem, err)
		}
		info, err := os.Stat(stem)
		if err != nil {
			return err
		}
		total += info.Size()
		args = append(args, "-format_whitelist", format, "-codec_whitelist", allowedCodecs, "-threads", "1", "-f", format, "-i", stem)
	}
	var graph bytes.Buffer
	for i := range stems {
		fmt.Fprintf(&graph, "[%d:a:0]aresample=%d[s%d];", i, SampleRate, i)
	}
	for i := range stems {
		fmt.Fprintf(&graph, "[s%d]", i)
	}
	fmt.Fprintf(&graph, "amix=inputs=%d:normalize=0", len(stems))
	// Changing the sample rate shifts pitch and speed together; atempo then
	// corrects the speed without touching the pitch.
	pitch := semitoneRatio(opts.Semitones)
	if pitch != 1 {
		fmt.Fprintf(&graph, ",asetrate=%d,aresample=%d", int(SampleRate*pitch+0.5), SampleRate)
	}
	tempo := opts.Speed / pitch
	for ; tempo < 0.5; tempo /= 0.5 { // the slowest that one atempo can go
		graph.WriteString(",atempo=0.5")
	}
	if tempo != 1 {
		fmt.Fprintf(&graph, ",atempo=%.6f", tempo)
	}
	fmt.Fprintf(&graph, ",alimiter=limit=0.98:level=0,%s[out]", opts.Format.filter)

	args = append(args, "-filter_complex", graph.String(), "-map", "[out]")
	args = append(args, opts.Format.args...)
	_, err := sandbox.Run(ctx, sandbox.Spec{
		Path: t.ffmpeg, Args: append(args, dst), Dir: filepath.Dir(dst), ReadOnly: stems,
		Timeout: 15 * time.Minute, MaxFileSize: 4 << 30, MaxMemory: maxMemory,
	})
	return err
}

func semitoneRatio(semitones float64) float64 { return math.Pow(2, semitones/12) }

func size(d time.Duration) uint64 { return uint64(d.Seconds() * bytesPerSecond) }

func seconds(d time.Duration) string { return strconv.FormatFloat(d.Seconds(), 'f', 3, 64) }
