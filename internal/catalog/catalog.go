// Package catalog lists the AI models that the program may use.
//
// It is the single source of truth: users pick a model by ID, and only the
// files listed here, matching the hashes listed here, are ever loaded.
package catalog

import "slices"

// Model is one choice offered to the user.
type Model struct {
	ID    string   `json:"id"`
	Label string   `json:"label"`
	Note  string   `json:"note"`
	Stems []string `json:"stems"` // in the order the player shows them
	Files []File   `json:"-"`
	// Blend says how much each file contributes to each stem, in the model's
	// own source order (drums, bass, other, vocals). Nil means equally.
	Blend [][]float64 `json:"-"`
}

// File is one weights file.
type File struct {
	Name   string
	URL    string
	SHA256 string
	Size   int64
}

const huggingFace = "https://huggingface.co/"

// Default is the model used when the user does not choose one.
const Default = "6stem"

// Models lists every available model, default first.
var Models = []Model{
	{
		ID:    "6stem",
		Label: "6 stems",
		Note:  "Vocals, drums, bass, guitar, piano, other. Piano can sound rough.",
		Stems: []string{"vocals", "drums", "bass", "guitar", "piano", "other"},
		Files: []File{hf("HTDemucs-6s", "5c90dfd2", "3c5ee475be622df764938de97e4281a7b07ffa58",
			"d2a1745f0744721f6b8ca5bf469b67c651ea5ed1b52998cab033b2158609d411", 54885744)},
	},
	{
		ID:    "4stem",
		Label: "4 stems",
		Note:  "Vocals, drums, bass, other. Cleaner, but guitar and keys stay together.",
		Stems: []string{"vocals", "drums", "bass", "other"},
		Files: []File{hf("HTDemucs", "955717e8", "cbc8a9b1a87023b7fd74e7b3412e6321c0eab003",
			"d9fa14133cfcc034a6758923bb3a8ca9f8dfd0b582134643bbf83f72c17576dd", 84025440)},
	},
	{
		ID:    "4stem-hq",
		Label: "4 stems, best quality",
		Note:  "Uses a specialist model for each stem. Takes about four times as long.",
		Stems: []string{"vocals", "drums", "bass", "other"},
		Files: []File{
			hf("HTDemucs-ft", "f7e0c4bc", "d74ac89c3a1e874fc78f152555cf4d8533f06cd4",
				"2c85ab3c62dd6edd8e0b965e38b16fd1cdde357cc25de6b6bc9ce7c83f60925f", 84025440),
			hf("HTDemucs-ft", "d12395a8", "d74ac89c3a1e874fc78f152555cf4d8533f06cd4",
				"5b01a97567ae9a3178a6236fb520251045c03eb8834bc8c24a4eec11d6c8fb56", 84025440),
			hf("HTDemucs-ft", "92cfc3b6", "d74ac89c3a1e874fc78f152555cf4d8533f06cd4",
				"a241863551f30d01c42bd7b97da40839922ead3acb0f1fcab25682f55b4eeb59", 84025440),
			hf("HTDemucs-ft", "04573f0d", "d74ac89c3a1e874fc78f152555cf4d8533f06cd4",
				"68854b0d7c2b3274723b5761f6fd9f5aec5f1bcd3f0de7c1669546fdb7871b7c", 84025440),
		},
		Blend: [][]float64{{1, 0, 0, 0}, {0, 1, 0, 0}, {0, 0, 1, 0}, {0, 0, 0, 1}},
	},
}

func hf(repo, signature, revision, sha256 string, size int64) File {
	name := signature + ".safetensors"
	return File{Name: name, URL: huggingFace + "adefossez/" + repo + "/resolve/" + revision + "/" + name, SHA256: sha256, Size: size}
}

// Bars is the model that finds out where bars begin. It belongs to every installation,
// but songs can be separated without it.
var Bars = Model{
	ID:    "bars",
	Label: "Beat This!",
	Files: []File{{
		Name:   "beat-this-final0.safetensors",
		URL:    huggingFace + "safe-models/beat-this-final0/resolve/39ec64821baf38aa16fafa500a91379c16db0062/model.safetensors",
		SHA256: "f758c77ba5d862cad3718a95705964e9af55298b1fb3544c62c9d79184ea0f2e",
		Size:   81029488,
	}},
}

// Find returns the separation model with the given ID.
func Find(id string) (Model, bool) {
	i := slices.IndexFunc(Models, func(m Model) bool { return m.ID == id })
	if i < 0 {
		return Model{}, false
	}
	return Models[i], true
}

// HasStem reports whether the model produces the named stem.
func (m Model) HasStem(name string) bool { return slices.Contains(m.Stems, name) }

// IDs lists the model IDs, for help text.
func IDs() []string {
	ids := make([]string, len(Models))
	for i, m := range Models {
		ids[i] = m.ID
	}
	return ids
}
