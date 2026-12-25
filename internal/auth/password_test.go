package auth

import (
	"strings"
	"testing"
)

func TestHashAndVerify(t *testing.T) {
	hash, err := Hash(t.Context(), "correct horse battery")
	if err != nil || !strings.HasPrefix(hash, "$argon2id$") {
		t.Fatal(hash, err)
	}
	other, _ := Hash(t.Context(), "correct horse battery")
	if hash == other {
		t.Error("salts repeat")
	}
	for password, want := range map[string]bool{"correct horse battery": true, "correct horse batterz": false, "": false} {
		if ok, err := Verify(t.Context(), password, hash); ok != want || err != nil {
			t.Errorf("%q: got %v, %v", password, ok, err)
		}
	}
	if _, err := Verify(t.Context(), "x", "$2a$nonsense"); err == nil {
		t.Error("malformed hash accepted")
	}
	if err := VerifyNobody(t.Context(), "x"); err != nil {
		t.Errorf("decoy is malformed: %v", err)
	}
}

func TestCheckPassword(t *testing.T) {
	for password, ok := range map[string]bool{
		"short":                     false,
		"password1234":              false,
		"passwordpassword":          false,
		"aaaaaaaaaaaaaaaa":          false,
		"alicealicealice1":          false,
		strings.Repeat("abcd ", 50): false,
		"plough furrow banjo":       true,
		"Zwölf Boxkämpfer":          true,
	} {
		if err := CheckPassword(password, "alice"); (err == nil) != ok {
			t.Errorf("%q: got %v, want ok=%v", password, err, ok)
		}
	}
}

func TestSecrets(t *testing.T) {
	a, b := NewSecret(), NewSecret()
	if a == b || len(a) < 43 || string(HashSecret(a)) == string(HashSecret(b)) {
		t.Error("weak secrets")
	}
}
