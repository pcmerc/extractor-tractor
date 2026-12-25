package setup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pcmerc/extractor-tractor/internal/catalog"
)

func serve(t *testing.T, handler http.HandlerFunc) string {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	old := client.Transport
	client.Transport = server.Client().Transport
	t.Cleanup(func() { client.Transport = old })
	return server.URL
}

func model(url, content string) catalog.Model {
	sum := sha256.Sum256([]byte(content))
	return catalog.Model{Files: []catalog.File{{Name: "a.safetensors", URL: url, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(content))}}}
}

func TestInstallModel(t *testing.T) {
	requests := 0
	url := serve(t, func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.Write([]byte("weights"))
	})
	dir := filepath.Join(t.TempDir(), "models")
	m := model(url, "weights")
	var done, total int64
	for range 2 { // the second time finds the file in place
		if err := InstallModel(context.Background(), m, dir, func(d, t int64) { done, total = d, t }); err != nil {
			t.Fatal(err)
		}
	}
	if requests != 1 || done != 7 || total != 7 {
		t.Errorf("requests %d, progress %d/%d", requests, done, total)
	}
	// A damaged file is replaced.
	path := filepath.Join(dir, "a.safetensors")
	if err := os.WriteFile(path, []byte("wEights"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := InstallModel(context.Background(), m, dir, func(int64, int64) {}); err != nil {
		t.Fatal(err)
	}
	if err := Verify(path, m.Files[0]); err != nil {
		t.Error(err)
	}
}

func TestInstallModelRejects(t *testing.T) {
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("weights")) }))
	defer plain.Close()
	for name, test := range map[string]struct {
		handler http.HandlerFunc
		want    string
	}{
		"other contents":   {func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("malware")) }, "not the expected"},
		"endless file":     {func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(strings.Repeat("weights", 1000))) }, "not the expected"},
		"cut short":        {func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("wei")) }, "not the expected"},
		"missing":          {http.NotFound, "404"},
		"redirect to http": {func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, plain.URL, http.StatusFound) }, "unencrypted"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			err := InstallModel(context.Background(), model(serve(t, test.handler), "weights"), dir, func(int64, int64) {})
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Errorf("got %v, want %q", err, test.want)
			}
			if entries, _ := os.ReadDir(dir); len(entries) != 0 {
				t.Errorf("left %v behind", entries)
			}
		})
	}
}
