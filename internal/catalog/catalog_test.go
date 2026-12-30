package catalog

import (
	"regexp"
	"slices"
	"testing"
)

// Weights must be pinned completely, or the program would load whatever a
// server happens to send.
func TestModelsArePinned(t *testing.T) {
	url := regexp.MustCompile(`^https://huggingface\.co/(adefossez|safe-models)/[A-Za-z0-9-]+/resolve/[0-9a-f]{40}/([0-9a-f]{8}|model)\.safetensors$`)
	sum := regexp.MustCompile(`^[0-9a-f]{64}$`)
	names := map[string]bool{}
	for _, model := range append(slices.Clone(Models), Bars) {
		for _, file := range model.Files {
			if !url.MatchString(file.URL) || !sum.MatchString(file.SHA256) || file.Size <= 0 {
				t.Errorf("%s: %s is not pinned to a revision, hash and size", model.ID, file.Name)
			}
			if names[file.Name] {
				t.Errorf("two files are called %s", file.Name)
			}
			names[file.Name] = true
		}
		if model.Blend != nil && len(model.Blend) != len(model.Files) {
			t.Errorf("%s: %d blend rows for %d files", model.ID, len(model.Blend), len(model.Files))
		}
	}
	if _, ok := Find(Bars.ID); ok {
		t.Error("the model for bars can be chosen for separating songs")
	}
	if _, ok := Find(Default); !ok {
		t.Error("the default model does not exist")
	}
}
