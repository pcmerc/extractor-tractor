package main

import (
	"testing"

	"github.com/pcmerc/extractor-tractor/internal/auth"
	"github.com/pcmerc/extractor-tractor/internal/store"
)

func TestOneStep(t *testing.T) {
	dir := t.TempDir()
	open := func() *store.Store {
		db, err := store.Open(t.Context(), dir)
		if err != nil {
			t.Fatal(err)
		}
		return db
	}
	db := open()
	user, _ := db.CreateUser(t.Context(), "anna", "x", "")
	db.SetAuthenticator(t.Context(), user.ID, []byte("sealed"), 1)
	db.AddPasskey(t.Context(), user.ID, store.Passkey{Passkey: auth.Passkey{ID: []byte("id"), Key: []byte("key")}, Name: "Phone"})
	db.Close()

	if err := cmdUser(t.Context(), []string{"one-step", "-data-dir", dir, "nobody"}); err == nil {
		t.Error("nobody has an account")
	}
	if err := cmdUser(t.Context(), []string{"one-step", "-data-dir", dir, "Anna"}); err != nil {
		t.Fatal(err)
	}
	db = open()
	defer db.Close()
	if security, err := db.Security(t.Context(), user.ID); err != nil || security.SecondStep() {
		t.Errorf("got %+v, %v", security, err)
	}
}

func TestAdminCommands(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	user, _ := db.CreateUser(t.Context(), "anna", "x", "")

	if err := cmdUser(t.Context(), []string{"admin", "-data-dir", dir, "nobody"}); err == nil {
		t.Error("nobody has an account")
	}
	// Twice each, because the second time has nothing to do.
	for _, command := range []string{"admin", "admin", "not-admin", "not-admin"} {
		if err := cmdUser(t.Context(), []string{command, "-data-dir", dir, "Anna"}); err != nil {
			t.Fatal(command, err)
		}
		if admin, err := db.IsAdmin(t.Context(), user.ID); err != nil || admin != (command == "admin") {
			t.Errorf("after %s: admin %v, %v", command, admin, err)
		}
	}
}
