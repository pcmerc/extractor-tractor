package setup

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/pcmerc/extractor-tractor/worker"
)

// What a PyTorch can be built for.
const (
	NVIDIA = "nvidia"
	AMD    = "amd"
	Intel  = "intel"
	Apple  = "apple"
	None   = "none" // the processor only
)

// Auto asks Choose to look at this machine.
const Auto = "auto"

// Build names one PyTorch to install.
type Build struct {
	GPU string
	// Chips are the kinds of AMD chips to support, such as gfx1100. Each needs
	// a large package of its own.
	Chips []string
}

func (b Build) String() string {
	name := map[string]string{NVIDIA: "NVIDIA GPUs", AMD: "AMD GPUs", Intel: "Intel GPUs", Apple: "Macs", None: "the processor only"}[b.GPU]
	if len(b.Chips) > 0 {
		name += " (" + strings.Join(b.Chips, ", ") + ")"
	}
	return name
}

// Builds lists what PyTorch exists for on a system.
func Builds(system, arch string) []string {
	switch system + "/" + arch {
	case "linux/amd64":
		return []string{NVIDIA, AMD, Intel, None}
	case "windows/amd64":
		return []string{NVIDIA, Intel, None}
	case "linux/arm64":
		return []string{NVIDIA, None}
	case "darwin/arm64":
		return []string{Apple}
	}
	return nil
}

// pytorch is where the builds come from that PyPI doesn't have. The hashes in
// the lock files decide what is accepted from it, as for every other source.
const pytorch = "https://download.pytorch.org/whl/"

// source returns the lock file for a build, the folder of PyTorch's own index
// that it needs, if any, and the size of the download for people.
func (b Build) source(system string) (lock []byte, index, size string, err error) {
	switch b.GPU {
	case Apple:
		return worker.Requirements, "", "about 200 MB", nil
	case NVIDIA:
		if system == "windows" {
			index = "cu132"
		}
		return worker.Requirements, index, "several GB", nil
	case AMD:
		lock, err = onlyChips(worker.RequirementsROCm, b.Chips)
		return lock, "rocm10.2", "about 3 GB, or more for several kinds of chips", err
	case Intel:
		return worker.RequirementsXPU, "xpu", "about 2 GB", nil
	case None:
		return worker.RequirementsCPU, "cpu", "about 300 MB", nil
	}
	return nil, "", "", fmt.Errorf("unknown GPU %q", b.GPU)
}

const chipPackage = "rocm-sdk-device-"

// AMDChips lists the chips that PyTorch supports.
func AMDChips() []string {
	var chips []string
	for line := range bytes.Lines(worker.RequirementsROCm) {
		if name, _, found := strings.Cut(string(line), "=="); found {
			if chip, found := strings.CutPrefix(name, chipPackage); found {
				chips = append(chips, chip)
			}
		}
	}
	return chips
}

// onlyChips leaves out the packages for other AMD chips.
func onlyChips(lock []byte, chips []string) ([]byte, error) {
	if len(chips) == 0 {
		return nil, errors.New("no AMD chips to support")
	}
	for _, chip := range chips {
		if !slices.Contains(AMDChips(), chip) {
			return nil, fmt.Errorf("PyTorch does not support the AMD chip %q; it supports %s", chip, strings.Join(AMDChips(), ", "))
		}
	}
	var kept []byte
	keep := true
	for line := range bytes.Lines(lock) {
		// A package starts at the beginning of a line; what follows is indented.
		if line[0] != ' ' {
			name, _, _ := strings.Cut(string(line), "==")
			chip, special := strings.CutPrefix(name, chipPackage)
			keep = !special || slices.Contains(chips, chip)
		}
		if keep {
			kept = append(kept, line...)
		}
	}
	return kept, nil
}

// Choose settles which build to install under dir, and explains it. gpu is one
// of the constants above, or empty to keep what is there and otherwise look at
// the machine. chips are for AMD only; by default they are those in the machine.
func Choose(gpu string, chips []string, dir string) (Build, string, error) {
	return choose(gpu, chips, dir, runtime.GOOS, runtime.GOARCH, systemRoot())
}

func systemRoot() string {
	if runtime.GOOS == "windows" {
		return os.Getenv("SYSTEMROOT")
	}
	return "/"
}

func choose(gpu string, chips []string, dir, system, arch, root string) (Build, string, error) {
	builds := Builds(system, arch)
	if builds == nil {
		return Build{}, "", errors.New("there is no PyTorch for this system; use an engine on another machine with -backend")
	}
	if len(chips) > 0 && gpu != AMD {
		return Build{}, "", errors.New("AMD chips can only be chosen together with -gpu amd")
	}
	if gpu == "" {
		if build, ok := Installed(dir); ok && slices.Contains(builds, build.GPU) {
			return build, "Keeping the engine for " + build.String() + ". To look for a GPU again, use -gpu auto.", nil
		}
		gpu = Auto
	}
	if gpu == Auto {
		build, note := detect(system, arch, root)
		return build, note, nil
	}
	if !slices.Contains(builds, gpu) {
		return Build{}, "", fmt.Errorf("there is no PyTorch for -gpu %s on this system; it can be %s or %s", gpu, Auto, strings.Join(builds, ", "))
	}
	build := Build{GPU: gpu, Chips: chips}
	if gpu == AMD {
		if len(chips) == 0 {
			found, others := amdChips(root)
			if len(found) == 0 {
				problem := "found no AMD GPU, or its driver amdgpu is not running"
				if len(others) > 0 {
					problem = "PyTorch does not support the AMD chip " + strings.Join(others, ", ")
				}
				return Build{}, "", fmt.Errorf("%s; to install for another machine, name its chips with -amd-chips: %s", problem, strings.Join(AMDChips(), ", "))
			}
			build.Chips = found
		}
		if _, _, _, err := build.source(system); err != nil {
			return Build{}, "", err
		}
	}
	return build, "", nil
}

// detect finds the GPU to use on a machine. It only reads what the drivers
// tell, so it can't say whether the GPU works; the worker tries that.
func detect(system, arch, root string) (Build, string) {
	builds := Builds(system, arch)
	exists := func(path string) bool {
		_, err := os.Stat(filepath.Join(root, path))
		return err == nil
	}
	const none = "Found no GPU that PyTorch can use, so songs are separated on the processor."
	switch system {
	case "darwin":
		return Build{GPU: Apple}, ""
	case "windows":
		if exists("System32/nvcuda.dll") {
			return Build{GPU: NVIDIA}, "Found an NVIDIA GPU."
		}
		if exists("System32/ze_loader.dll") {
			return Build{GPU: None}, none + " There is an Intel GPU, though. If it is an Arc or part of a Core Ultra, try -gpu intel."
		}
		return Build{GPU: None}, none
	}
	// The second one is for Linux inside Windows, where the driver is outside.
	if exists("proc/driver/nvidia/version") || exists("usr/lib/wsl/lib/libcuda.so.1") {
		return Build{GPU: NVIDIA}, "Found an NVIDIA GPU."
	}
	note := none
	if slices.Contains(builds, AMD) {
		chips, others := amdChips(root)
		if len(chips) > 0 {
			return Build{GPU: AMD, Chips: chips}, "Found an AMD GPU (" + strings.Join(chips, ", ") + ")."
		}
		if len(others) > 0 {
			note += " PyTorch does not support the AMD chip " + strings.Join(others, ", ") + "."
		}
	}
	if slices.Contains(builds, Intel) {
		separate, builtIn := intelGPUs(root)
		if separate {
			return Build{GPU: Intel}, "Found an Intel GPU."
		}
		if builtIn {
			note += " There is an Intel GPU in the processor. If that is a Core Ultra, try -gpu intel."
		}
	}
	return Build{GPU: None}, note
}

// amdChips reads from the kernel which AMD chips there are, and sorts them by
// whether PyTorch supports them.
func amdChips(root string) (supported, others []string) {
	add := func(chip string) {
		list := &others
		if slices.Contains(AMDChips(), chip) {
			list = &supported
		}
		if !slices.Contains(*list, chip) {
			*list = append(*list, chip)
		}
	}
	// The usual way to use a chip as if it were a similar one: "10.3.0".
	var major, minor, step int
	if n, _ := fmt.Sscanf(os.Getenv("HSA_OVERRIDE_GFX_VERSION"), "%d.%d.%d", &major, &minor, &step); n == 3 {
		add(chipName(major, minor, step))
		return supported, others
	}
	nodes, _ := filepath.Glob(filepath.Join(root, "sys/class/kfd/kfd/topology/nodes/*/properties"))
	for _, node := range nodes {
		data, _ := os.ReadFile(node)
		for line := range strings.Lines(string(data)) {
			value, found := strings.CutPrefix(line, "gfx_target_version ")
			// The processor is also a node, with version 0.
			if version, _ := strconv.Atoi(strings.TrimSpace(value)); found && version > 0 {
				add(chipName(version/10000, version/100%100, version%100))
			}
		}
	}
	return supported, others
}

func chipName(major, minor, step int) string { return fmt.Sprintf("gfx%d%x%x", major, minor, step) }

// intelGPUs reports whether there is an Intel graphics card, and whether there
// is an Intel GPU inside the processor.
func intelGPUs(root string) (separate, builtIn bool) {
	devices, _ := filepath.Glob(filepath.Join(root, "sys/bus/pci/devices/*"))
	for _, device := range devices {
		vendor, _ := os.ReadFile(filepath.Join(device, "vendor"))
		class, _ := os.ReadFile(filepath.Join(device, "class"))
		if strings.TrimSpace(string(vendor)) != "0x8086" || !strings.HasPrefix(string(class), "0x03") {
			continue
		}
		// Intel processors always have their own GPU at this address.
		if filepath.Base(device) == "0000:00:02.0" {
			builtIn = true
		} else {
			separate = true
		}
	}
	return separate, builtIn
}

var installedFormat = regexp.MustCompile(`^[0-9a-f]{64} ([a-z]+) ([a-z0-9,]*)$`)

// Installed returns the build that InstallPython put under dir.
func Installed(dir string) (Build, bool) {
	text, _ := os.ReadFile(marker(dir))
	match := installedFormat.FindStringSubmatch(string(text))
	if match == nil {
		return Build{}, false
	}
	build := Build{GPU: match[1]}
	if match[2] != "" {
		build.Chips = strings.Split(match[2], ",")
	}
	return build, true
}

// marker is the file that says what was installed. It is written last.
func marker(dir string) string { return filepath.Join(dir, "venv", "installed") }
