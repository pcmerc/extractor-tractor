package setup

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/pcmerc/extractor-tractor/worker"
)

// machine creates the files by which drivers show what there is.
func machine(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestDetect(t *testing.T) {
	const nodes, pci = "sys/class/kfd/kfd/topology/nodes/", "sys/bus/pci/devices/"
	node := func(version string) string {
		return "cpu_cores_count 0\nsimd_count 32\ngfx_target_version " + version + "\nvendor_id 4098\n"
	}
	processor := map[string]string{nodes + "0/properties": node("0")}
	with := func(maps ...map[string]string) map[string]string {
		all := map[string]string{}
		for _, m := range maps {
			for name, content := range m {
				all[name] = content
			}
		}
		return all
	}
	radeon := with(processor, map[string]string{nodes + "1/properties": node("110000")})
	builtIn := map[string]string{pci + "0000:00:02.0/vendor": "0x8086\n", pci + "0000:00:02.0/class": "0x030000\n"}
	arc := map[string]string{pci + "0000:03:00.0/vendor": "0x8086\n", pci + "0000:03:00.0/class": "0x030000\n"}
	network := map[string]string{pci + "0000:04:00.0/vendor": "0x8086\n", pci + "0000:04:00.0/class": "0x020000\n"}
	nvidia := map[string]string{"proc/driver/nvidia/version": "NVRM version"}

	for name, test := range map[string]struct {
		system, arch string
		files        map[string]string
		override     string
		gpu          string
		chips        string
		note         string
	}{
		"nothing":               {"linux", "amd64", processor, "", None, "", "no GPU"},
		"NVIDIA":                {"linux", "amd64", nvidia, "", NVIDIA, "", "NVIDIA"},
		"NVIDIA in WSL":         {"linux", "amd64", map[string]string{"usr/lib/wsl/lib/libcuda.so.1": ""}, "", NVIDIA, "", "NVIDIA"},
		"NVIDIA on Arm":         {"linux", "arm64", nvidia, "", NVIDIA, "", "NVIDIA"},
		"Radeon":                {"linux", "amd64", radeon, "", AMD, "gfx1100", "gfx1100"},
		"Radeon beside NVIDIA":  {"linux", "amd64", with(radeon, nvidia), "", NVIDIA, "", "NVIDIA"},
		"Radeon on Arm":         {"linux", "arm64", radeon, "", None, "", "no GPU"},
		"two of a kind":         {"linux", "amd64", with(radeon, map[string]string{nodes + "2/properties": node("110000")}), "", AMD, "gfx1100", ""},
		"supported and not":     {"linux", "amd64", with(radeon, map[string]string{nodes + "2/properties": node("100306")}), "", AMD, "gfx1100", ""},
		"Instinct":              {"linux", "amd64", map[string]string{nodes + "4/properties": node("90010")}, "", AMD, "gfx90a", ""},
		"unsupported AMD":       {"linux", "amd64", map[string]string{nodes + "1/properties": node("100301")}, "", None, "", "gfx1031"},
		"AMD with override":     {"linux", "amd64", map[string]string{nodes + "1/properties": node("100301")}, "10.3.0", AMD, "gfx1030", ""},
		"Arc":                   {"linux", "amd64", with(builtIn, arc), "", Intel, "", "Intel"},
		"Intel in processor":    {"linux", "amd64", builtIn, "", None, "", "-gpu intel"},
		"Intel network card":    {"linux", "amd64", network, "", None, "", "no GPU"},
		"Windows with NVIDIA":   {"windows", "amd64", map[string]string{"System32/nvcuda.dll": ""}, "", NVIDIA, "", ""},
		"Windows with Intel":    {"windows", "amd64", map[string]string{"System32/ze_loader.dll": ""}, "", None, "", "-gpu intel"},
		"Windows without a GPU": {"windows", "amd64", nil, "", None, "", "no GPU"},
		"Mac":                   {"darwin", "arm64", nil, "", Apple, "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("HSA_OVERRIDE_GFX_VERSION", test.override)
			build, note, err := choose("", nil, t.TempDir(), test.system, test.arch, machine(t, test.files))
			if err != nil || build.GPU != test.gpu || strings.Join(build.Chips, ",") != test.chips || !strings.Contains(note, test.note) {
				t.Errorf("got %+v, %q, %v", build, note, err)
			}
		})
	}
}

func TestChoose(t *testing.T) {
	t.Setenv("HSA_OVERRIDE_GFX_VERSION", "")
	nothing := t.TempDir()
	for _, test := range []struct {
		gpu, chips, system, arch string
		want                     string // the build, or part of the error
	}{
		{"none", "", "linux", "amd64", "the processor only"},
		{"intel", "", "windows", "amd64", "Intel GPUs"},
		{"amd", "gfx1100,gfx1201", "linux", "amd64", "AMD GPUs (gfx1100, gfx1201)"},
		{"amd", "", "linux", "amd64", "found no AMD GPU"},
		{"amd", "gfx1036", "linux", "amd64", "does not support"},
		{"amd", "gfx1100", "windows", "amd64", "nvidia, intel, none"},
		{"nvidia", "gfx1100", "linux", "amd64", "together with -gpu amd"},
		{"intel", "", "linux", "arm64", "no PyTorch for -gpu intel"},
		{"none", "", "darwin", "arm64", "no PyTorch for -gpu none"},
		{"vulkan", "", "linux", "amd64", "no PyTorch for -gpu vulkan"},
		{"", "", "darwin", "amd64", "another machine"},
	} {
		var chips []string
		if test.chips != "" {
			chips = strings.Split(test.chips, ",")
		}
		build, _, err := choose(test.gpu, chips, nothing, test.system, test.arch, nothing)
		got := build.String()
		if err != nil {
			got = err.Error()
		}
		if !strings.Contains(got, test.want) {
			t.Errorf("-gpu %s on %s: got %q, want %q", test.gpu, test.system, got, test.want)
		}
	}
}

func TestChoiceIsRemembered(t *testing.T) {
	dir, radeon := t.TempDir(), machine(t, map[string]string{"sys/class/kfd/kfd/topology/nodes/1/properties": "gfx_target_version 110000\n"})
	if err := os.MkdirAll(filepath.Join(dir, "venv"), 0o755); err != nil {
		t.Fatal(err)
	}
	for installed, want := range map[string]struct{ kept, auto string }{
		strings.Repeat("a", 64) + " none ":               {"the processor only", "AMD GPUs (gfx1100)"},
		strings.Repeat("a", 64) + " amd gfx1030,gfx1201": {"AMD GPUs (gfx1030, gfx1201)", "AMD GPUs (gfx1100)"},
		strings.Repeat("a", 64):                          {"AMD GPUs (gfx1100)", "AMD GPUs (gfx1100)"}, // version 0.1
	} {
		if err := os.WriteFile(marker(dir), []byte(installed), 0o644); err != nil {
			t.Fatal(err)
		}
		kept, _, err := choose("", nil, dir, "linux", "amd64", radeon)
		if err != nil || kept.String() != want.kept {
			t.Errorf("after %q: got %s, %v", installed, kept, err)
		}
		auto, _, err := choose(Auto, nil, dir, "linux", "amd64", radeon)
		if err != nil || auto.String() != want.auto {
			t.Errorf("auto after %q: got %s, %v", installed, auto, err)
		}
	}
}

func TestOnlyChips(t *testing.T) {
	if chips := AMDChips(); len(chips) < 10 || !slices.Contains(chips, "gfx1100") || slices.Contains(chips, "") {
		t.Fatalf("chips: %q", chips)
	}
	lock, err := onlyChips(worker.RequirementsROCm, []string{"gfx1100", "gfx1201"})
	if err != nil {
		t.Fatal(err)
	}
	if n := bytes.Count(lock, []byte("\nrocm-sdk-device-")); n != 2 {
		t.Errorf("%d packages for chips, want 2", n)
	}
	// Nothing but the other chips' packages may be missing, hashes included.
	missing := len(AMDChips()) - 2
	count := func(data []byte, text string) int { return bytes.Count(data, []byte(text)) }
	if got := count(worker.RequirementsROCm, "\n") - count(lock, "\n"); got < 2*missing || got > 8*missing {
		t.Errorf("%d lines are gone for %d packages", got, missing)
	}
	if count(worker.RequirementsROCm, "==")-count(lock, "==") < missing || !bytes.Contains(lock, []byte("\ntorch==")) || !bytes.Contains(lock, []byte("\ntyping-extensions==")) {
		t.Error("the wrong packages were left out")
	}
}

// Every build has to be of the same PyTorch, and every package has to be pinned.
func TestLocks(t *testing.T) {
	version := func(lock []byte) string {
		_, rest, _ := strings.Cut(string(lock), "\ntorch==")
		return rest[:strings.IndexAny(rest, "+ ")]
	}
	for _, build := range []Build{{GPU: NVIDIA}, {GPU: AMD, Chips: AMDChips()}, {GPU: Intel}, {GPU: None}} {
		lock, index, _, err := build.source("linux")
		if err != nil {
			t.Fatal(err)
		}
		if got, want := version(lock), version(worker.Requirements); got != want {
			t.Errorf("%s: PyTorch %s, want %s", build, got, want)
		}
		if index != "" && !bytes.Contains(lock, []byte("+"+index+" ")) {
			t.Errorf("%s: PyTorch's index %s doesn't fit the lock file", build, index)
		}
		for line := range strings.Lines(string(lock)) {
			if !strings.ContainsRune(" #\n", rune(line[0])) && !strings.HasSuffix(line, " \\\n") {
				t.Errorf("%s: no hash for %s", build, line)
			}
		}
	}
	if _, index, _, _ := (Build{GPU: NVIDIA}).source("windows"); !bytes.Contains(worker.Requirements, []byte("+"+index+" ")) {
		t.Errorf("PyTorch's index %s for Windows doesn't fit the lock file", index)
	}
}
