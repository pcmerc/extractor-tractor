// Package auth hashes passwords and creates secrets.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

// Argon2id settings: 64 MiB, comfortably above the OWASP minimum.
const (
	memoryKiB = 64 << 10
	passes    = 2
	lanes     = 1
	keyLen    = 32
	saltLen   = 16
)

// Password length limits. Length matters far more than symbols, so there are
// no rules about character classes.
const (
	MinPassword = 12
	MaxPassword = 200
)

// Each hash uses 64 MiB, so only a few may run at once. Otherwise a burst of
// sign-in attempts could exhaust the server's memory.
var slots = make(chan struct{}, 4)

func derive(ctx context.Context, password string, salt []byte, memory, time uint32, threads uint8, length uint32) ([]byte, error) {
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return argon2.IDKey([]byte(password), salt, time, memory, threads, length), nil
}

// Hash returns an encoded Argon2id hash of password.
func Hash(ctx context.Context, password string) (string, error) {
	salt := make([]byte, saltLen)
	rand.Read(salt)
	key, err := derive(ctx, password, salt, memoryKiB, passes, lanes, keyLen)
	if err != nil {
		return "", err
	}
	encode := base64.RawStdEncoding.EncodeToString
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, memoryKiB, passes, lanes, encode(salt), encode(key)), nil
}

// Verify reports whether password matches an encoded hash.
func Verify(ctx context.Context, password, encoded string) (bool, error) {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false, errors.New("auth: malformed hash")
	}
	var version int
	var memory, time uint32
	var threads uint8
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return false, errors.New("auth: unknown hash version")
	}
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &memory, &time, &threads); err != nil {
		return false, errors.New("auth: malformed hash")
	}
	salt, err1 := base64.RawStdEncoding.DecodeString(parts[4])
	want, err2 := base64.RawStdEncoding.DecodeString(parts[5])
	if err1 != nil || err2 != nil || len(want) == 0 {
		return false, errors.New("auth: malformed hash")
	}
	got, err := derive(ctx, password, salt, memory, time, threads, uint32(len(want)))
	if err != nil {
		return false, err
	}
	return subtle.ConstantTimeCompare(got, want) == 1, nil
}

// decoy is a hash of a random password. Checking it when a username does not
// exist takes as long as a real check, which hides who has an account.
const decoy = "$argon2id$v=19$m=65536,t=2,p=1$c29tZXJhbmRvbXNhbHQxMg$xzKH5cBWnTqBr0m4LJcYpUnxGzLxzJ0lQvS5m8M1o2k"

// VerifyNobody spends the same effort as Verify and never succeeds.
func VerifyNobody(ctx context.Context, password string) error {
	_, err := Verify(ctx, password, decoy)
	return err
}

var tooCommon = []string{"password", "qwerty", "123456", "letmein", "iloveyou", "abcdef", "extractor", "tractor"}

// CheckPassword returns a message for the user when password is unacceptable.
func CheckPassword(password, username string) error {
	length := utf8.RuneCountInString(password)
	switch {
	case !utf8.ValidString(password):
		return errors.New("Use ordinary text for the password.")
	case length < MinPassword:
		return fmt.Errorf("Use at least %d characters. A few unrelated words work well.", MinPassword)
	case length > MaxPassword:
		return fmt.Errorf("Use at most %d characters.", MaxPassword)
	}
	// Remove the guessable parts and see whether enough is left.
	rest := strings.ToLower(password)
	for _, word := range append(tooCommon, strings.ToLower(username)) {
		if word != "" {
			rest = strings.ReplaceAll(rest, word, "")
		}
	}
	distinct := map[rune]bool{}
	for _, r := range rest {
		distinct[r] = true
	}
	if len(distinct) < 5 {
		return errors.New("That password is too easy to guess. A few unrelated words work well.")
	}
	return nil
}

// NewSecret returns 256 random bits as URL-safe text, for sessions and tokens.
func NewSecret() string {
	raw := make([]byte, 32)
	rand.Read(raw)
	return base64.RawURLEncoding.EncodeToString(raw)
}

// HashSecret returns the form in which a random secret is stored, so that a
// leaked database does not contain usable sessions or invites. The secrets are
// random, so a fast hash is enough.
func HashSecret(secret string) []byte {
	sum := sha256.Sum256([]byte(secret))
	return sum[:]
}
