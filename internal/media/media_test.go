package media

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pcmerc/extractor-tractor/internal/sandbox"
)

func TestMain(m *testing.M) {
	sandbox.MaybeRunChild()
	os.Exit(m.Run())
}

func tools(t *testing.T) Tools {
	t.Helper()
	found, err := Find()
	if err != nil {
		t.Skip(err)
	}
	return found
}

// ffmpeg runs unconfined, to create test files.
func ffmpeg(t *testing.T, args ...string) {
	t.Helper()
	if out, err := exec.Command("ffmpeg", append([]string{"-v", "error", "-y"}, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg %v: %v\n%s", args, err, out)
	}
}

func readRaw(t *testing.T, path string) []float32 {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	samples := make([]float32, len(data)/4)
	for i := range samples {
		samples[i] = math.Float32frombits(binary.LittleEndian.Uint32(data[i*4:]))
	}
	return samples
}

func TestDecodesCommonFormats(t *testing.T) {
	tl := tools(t)
	for _, ext := range []string{"mp3", "flac", "wav", "m4a", "ogg", "opus", "aiff", "aac"} {
		t.Run(ext, func(t *testing.T) {
			in, out := t.TempDir(), t.TempDir()
			src := filepath.Join(in, "song."+ext)
			ffmpeg(t, "-f", "lavfi", "-i", "sine=440:d=3:r=48000", "-metadata", "title=x", src)
			got, err := tl.Decode(context.Background(), src, filepath.Join(out, "mix.f32"), time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			if math.Abs(got.Seconds()-3) > 0.2 {
				t.Errorf("duration %v, want about 3s", got)
			}
		})
	}
}

func TestDecodesFileWithCoverArt(t *testing.T) {
	tl := tools(t)
	dir := t.TempDir()
	cover, src := filepath.Join(dir, "cover.jpg"), filepath.Join(dir, "song.mp3")
	ffmpeg(t, "-f", "lavfi", "-i", "color=red:s=64x64", "-frames:v", "1", cover)
	ffmpeg(t, "-f", "lavfi", "-i", "sine=440:d=3", "-i", cover, "-map", "0:a", "-map", "1:v", "-c:v", "copy", "-disposition:v", "attached_pic", src)
	if _, err := tl.Decode(context.Background(), src, filepath.Join(t.TempDir(), "mix.f32"), time.Minute); err != nil {
		t.Fatal(err)
	}
}

func TestRefusesHostileFiles(t *testing.T) {
	tl := tools(t)
	secret := filepath.Join(t.TempDir(), "secret.wav")
	ffmpeg(t, "-f", "lavfi", "-i", "sine=440:d=3", secret)
	flac := filepath.Join(t.TempDir(), "a.flac")
	ffmpeg(t, "-f", "lavfi", "-i", "anoisesrc=d=3", flac)
	flacBytes, _ := os.ReadFile(flac)

	cases := map[string]struct {
		content []byte
		want    error
	}{
		"empty":           {nil, ErrUnsupported},
		"text":            {[]byte("hello, this is not audio"), ErrUnsupported},
		"playlist":        {[]byte("#EXTM3U\n#EXT-X-TARGETDURATION:10\n#EXTINF:10,\nfile://" + secret + "\n#EXT-X-ENDLIST\n"), ErrUnsupported},
		"concat script":   {[]byte("ffconcat version 1.0\nfile " + secret + "\n"), ErrUnsupported},
		"svg":             {[]byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`), ErrUnsupported},
		"playlist as mp3": {[]byte("ID3\x03\x00\x00\x00\x00\x00\x00#EXTM3U\n#EXTINF:10,\nfile://" + secret + "\n"), ErrNoAudio},
		"flac header":     {append([]byte("fLaC"), make([]byte, 4096)...), ErrNoAudio},
		"wav header":      {append([]byte("RIFF\xff\xff\xff\xffWAVE"), make([]byte, 4096)...), ErrNoAudio},
		"half a flac":     {flacBytes[:60], ErrNoAudio},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			src := filepath.Join(t.TempDir(), "input")
			os.WriteFile(src, c.content, 0o600)
			dst := filepath.Join(t.TempDir(), "mix.f32")
			if _, err := tl.Decode(context.Background(), src, dst, time.Minute); !errors.Is(err, c.want) {
				t.Errorf("got %v, want %v", err, c.want)
			}
		})
	}
}

// A MOV file can point at media in another file. That must not be followed.
func TestRefusesExternalReferences(t *testing.T) {
	tl := tools(t)
	dir := t.TempDir()
	src := filepath.Join(dir, "song.mov")
	ffmpeg(t, "-f", "lavfi", "-i", "sine=440:d=3", "-c:a", "pcm_s16le", src)
	data, _ := os.ReadFile(src)
	os.WriteFile(src, []byte(strings.Replace(string(data), "mdat", "free", 1)), 0o600)
	_, err := tl.Decode(context.Background(), src, filepath.Join(t.TempDir(), "mix.f32"), time.Minute)
	if err != nil && !errors.Is(err, ErrNoAudio) {
		t.Error(err)
	}
}

func TestDurationLimits(t *testing.T) {
	tl := tools(t)
	src := filepath.Join(t.TempDir(), "song.wav")
	ffmpeg(t, "-f", "lavfi", "-i", "sine=440:d=30", src)
	dst := filepath.Join(t.TempDir(), "mix.f32")
	if _, err := tl.Decode(context.Background(), src, dst, 10*time.Second); !errors.Is(err, ErrTooLong) {
		t.Errorf("got %v, want too long", err)
	}

	// An MP3 stream made by joining two files claims only the first's length.
	short, long, joined := filepath.Join(t.TempDir(), "a.mp3"), filepath.Join(t.TempDir(), "b.mp3"), filepath.Join(t.TempDir(), "c.mp3")
	ffmpeg(t, "-f", "lavfi", "-i", "sine=440:d=3", short)
	ffmpeg(t, "-f", "lavfi", "-i", "sine=440:d=60", "-id3v2_version", "0", "-write_xing", "0", long)
	a, _ := os.ReadFile(short)
	b, _ := os.ReadFile(long)
	os.WriteFile(joined, append(a, b...), 0o600)
	if _, err := tl.Decode(context.Background(), joined, dst, 10*time.Second); !errors.Is(err, ErrTooLong) {
		t.Errorf("lying header: got %v, want too long", err)
	}

	tiny := filepath.Join(t.TempDir(), "tiny.wav")
	ffmpeg(t, "-f", "lavfi", "-i", "sine=440:d=0.5", tiny)
	if _, err := tl.Decode(context.Background(), tiny, dst, time.Minute); !errors.Is(err, ErrTooShort) {
		t.Errorf("got %v, want too short", err)
	}
}

func TestEncodeAndMix(t *testing.T) {
	tl := tools(t)
	dir := t.TempDir()
	var stems []string
	for i, freq := range []string{"440", "660"} {
		wav, raw := filepath.Join(dir, "in.wav"), filepath.Join(dir, "in.f32")
		ffmpeg(t, "-f", "lavfi", "-i", "sine="+freq+":d=4", wav)
		if _, err := tl.Decode(context.Background(), wav, raw, time.Minute); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"flac", "wav", "mp3"} {
			format, _ := FindFormat(name)
			out := filepath.Join(dir, string(rune('a'+i))+"."+format.Ext)
			if err := tl.Encode(context.Background(), raw, out, format); err != nil {
				t.Fatal(err)
			}
			if name == "flac" {
				stems = append(stems, out)
			}
		}
	}

	format, _ := FindFormat("wav")
	out, raw := filepath.Join(dir, "mix.wav"), filepath.Join(dir, "mix.f32")
	if err := tl.Mix(context.Background(), stems, out, MixOptions{Speed: 0.5, Semitones: 12, Format: format}); err != nil {
		t.Fatal(err)
	}
	got, err := tl.Decode(context.Background(), out, raw, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(got.Seconds()-8) > 0.3 {
		t.Errorf("half speed gave %v, want about 8s", got)
	}
	// An octave up: 440 and 660 become 880 and 1320.
	samples := readRaw(t, raw)
	for freq, want := range map[float64]bool{440: false, 660: false, 880: true, 1320: true} {
		if level := tone(samples, freq); (level > 0.02) != want {
			t.Errorf("level at %v Hz is %.4f, want present=%v", freq, level, want)
		}
	}
	if err := tl.Mix(context.Background(), nil, out, MixOptions{Speed: 1, Format: format}); err == nil {
		t.Error("mixing nothing should fail")
	}
}

// tone measures the amplitude of one frequency in the middle second.
func tone(samples []float32, freq float64) float64 {
	start := len(samples)/2 - SampleRate
	start -= start % 2
	var re, im float64
	for i := range SampleRate {
		sin, cos := math.Sincos(2 * math.Pi * freq * float64(i) / SampleRate)
		v := float64(samples[start+2*i])
		re, im = re+v*cos, im+v*sin
	}
	return 2 * math.Hypot(re, im) / SampleRate
}

// Six decoders at once must fit into the memory limit.
func TestMixSixStems(t *testing.T) {
	tl, format := tools(t), mustFormat(t, "mp3")
	raw := filepath.Join(t.TempDir(), "tone.f32")
	if err := os.WriteFile(raw, make([]byte, 5*bytesPerSecond), 0o600); err != nil {
		t.Fatal(err)
	}
	var stems []string
	for i := range 6 {
		stem := filepath.Join(t.TempDir(), fmt.Sprintf("%d.flac", i))
		if err := tl.Encode(context.Background(), raw, stem, mustFormat(t, "flac")); err != nil {
			t.Fatal(err)
		}
		stems = append(stems, stem)
	}
	out := filepath.Join(t.TempDir(), "mix.mp3")
	if err := tl.Mix(context.Background(), stems, out, MixOptions{Speed: 0.7, Semitones: -3, Format: format}); err != nil {
		t.Fatal(err)
	}
}

func mustFormat(t *testing.T, name string) Format {
	t.Helper()
	format, ok := FindFormat(name)
	if !ok {
		t.Fatalf("no format %s", name)
	}
	return format
}

func TestCancel(t *testing.T) {
	tl := tools(t)
	src := filepath.Join(t.TempDir(), "song.wav")
	ffmpeg(t, "-f", "lavfi", "-i", "sine=440:d=3", src)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := tl.Decode(ctx, src, filepath.Join(t.TempDir(), "mix.f32"), time.Minute); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v, want canceled", err)
	}
}
