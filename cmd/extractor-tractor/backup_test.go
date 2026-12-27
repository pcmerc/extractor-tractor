package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/pcmerc/extractor-tractor/internal/store"
)

func TestBackupCommands(t *testing.T) {
	folder := t.TempDir()
	old, file := filepath.Join(folder, "old"), filepath.Join(folder, "site.tar")
	backup := func(args ...string) error { return cmdBackup(t.Context(), args) }
	restore := func(args ...string) error { return cmdRestore(t.Context(), args) }
	fails := func(err error, why string) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("got %v, want %q", err, why)
		}
	}

	fails(backup("-data-dir", old, file), "keeps nothing")
	db, err := store.Open(t.Context(), old)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.CreateUser(t.Context(), "anna", "x", ""); err != nil {
		t.Fatal(err)
	}
	if err := backup("-data-dir", old, file); err != nil {
		t.Fatal(err)
	}
	fails(backup("-data-dir", old, file), "exists already")
	if info, err := os.Stat(file); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("got %v, %v", info, err)
	}
	if entries, _ := os.ReadDir(folder); len(entries) != 2 {
		t.Errorf("got %v", entries)
	}

	if err := restore("-check", file); err != nil {
		t.Error(err)
	}
	fails(restore("-data-dir", old, file), "-replace")
	fails(restore("-data-dir", old, "-replace", file), "stop it first")
	db.Close()
	if err := restore("-data-dir", old, "-replace", file); err != nil {
		t.Error(err)
	}
	fresh := filepath.Join(folder, "new")
	if err := restore("-data-dir", fresh, file); err != nil {
		t.Fatal(err)
	}
	if db, err = store.Open(t.Context(), fresh); err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.UserByName(t.Context(), "anna"); err != nil {
		t.Error(err)
	}

	os.WriteFile(file, []byte("not a backup"), 0o600)
	fails(restore("-check", file), "isn't a backup")
}
