package store

import (
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pcmerc/extractor-tractor/internal/auth"
)

func TestTokens(t *testing.T) {
	s, ctx := open(t), t.Context()
	now := time.Now()
	s.now = func() time.Time { return now }
	alice := addUser(t, s, "alice")
	token := func(kind string) string {
		t.Helper()
		secret, err := s.CreateToken(ctx, alice.ID, kind, "data", time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		return secret
	}
	valid := func(secret, kind string) bool {
		_, _, err := s.Token(ctx, secret, kind)
		return err == nil
	}

	reset, other := token(TokenReset), token(TokenReset)
	if user, data, err := s.Token(ctx, reset, TokenReset); err != nil || user.ID != alice.ID || data != "data" {
		t.Errorf("got %+v, %q, %v", user, data, err)
	}
	if valid(reset, TokenEmail) || valid("guess", TokenReset) || !valid(other, TokenReset) {
		t.Error("the wrong tokens are valid")
	}
	first := token(TokenEmail)
	if second := token(TokenEmail); valid(first, TokenEmail) || !valid(second, TokenEmail) {
		t.Error("a new token of this kind should replace the old one")
	}

	// Only one of many simultaneous attempts may win.
	var wins atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if _, _, err := s.UseToken(ctx, reset, TokenReset); err == nil {
				wins.Add(1)
			} else if !errors.Is(err, ErrNotFound) {
				t.Error(err)
			}
		})
	}
	if wg.Wait(); wins.Load() != 1 {
		t.Errorf("used %d times", wins.Load())
	}

	second := token(TokenSecond)
	for i := range 4 {
		if _, err := s.TryToken(ctx, second, TokenSecond, 3); (err == nil) != (i < 3) {
			t.Errorf("attempt %d: %v", i+1, err)
		}
	}
	s.SetDisabled(ctx, alice.ID, true)
	s.SetDisabled(ctx, alice.ID, false)
	if valid(other, TokenReset) {
		t.Error("a link survived a block")
	}
	other = token(TokenReset)
	now = now.Add(2 * time.Minute)
	if valid(other, TokenReset) {
		t.Error("an old link is valid")
	}
}

func TestEmails(t *testing.T) {
	s, ctx := open(t), t.Context()
	alice, bob := addUser(t, s, "alice"), addUser(t, s, "bob")
	names := func(address string) (names []string) {
		users, err := s.UsersByEmail(ctx, address)
		if err != nil {
			t.Fatal(err)
		}
		for _, user := range users {
			names = append(names, user.Username)
		}
		return names
	}
	set := func(user User, address string) string {
		secret, _ := s.CreateToken(ctx, user.ID, TokenEmail, address, time.Hour)
		_, got, before, err := s.ConfirmEmail(ctx, secret)
		if err != nil || got != address {
			t.Fatalf("got %q, %v", got, err)
		}
		if _, _, _, err := s.ConfirmEmail(ctx, secret); !errors.Is(err, ErrNotFound) {
			t.Errorf("confirmed twice: %v", err)
		}
		return before
	}
	unconfirmed, _ := s.CreateToken(ctx, alice.ID, TokenEmail, "band@example.com", time.Hour)
	if got := names("band@example.com"); got != nil {
		t.Errorf("found %v before the address was confirmed", got)
	}
	if before := set(alice, "old@example.com"); before != "" {
		t.Errorf("before: %q", before)
	}
	if before := set(alice, "band@example.com"); before != "old@example.com" {
		t.Errorf("before: %q", before)
	}
	set(bob, "Band@Example.com")
	if got := names("band@example.com"); !slices.Equal(got, []string{"alice", "bob"}) {
		t.Errorf("got %v", got)
	}
	s.SetDisabled(ctx, bob.ID, true)
	link, _ := s.CreateToken(ctx, alice.ID, TokenReset, "", time.Hour)
	if err := s.RemoveEmail(ctx, alice.ID); err != nil {
		t.Fatal(err)
	}
	if got := names("band@example.com"); got != nil {
		t.Errorf("found %v", got)
	}
	for kind, secret := range map[string]string{TokenEmail: unconfirmed, TokenReset: link} {
		if _, _, err := s.Token(ctx, secret, kind); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s token is still valid", kind)
		}
	}
}

func TestResetPassword(t *testing.T) {
	s, ctx := open(t), t.Context()
	alice, bob := addUser(t, s, "alice"), addUser(t, s, "bob")
	codes, err := s.NewRecoveryCodes(ctx, alice.ID, false)
	if err != nil || len(codes) != auth.RecoveryCodes {
		t.Fatalf("got %q, %v", codes, err)
	}
	if again, _ := s.NewRecoveryCodes(ctx, alice.ID, true); again != nil {
		t.Error("replaced codes that were there")
	}
	link, _ := s.CreateToken(ctx, alice.ID, TokenReset, "", time.Hour)
	pending, _ := s.CreateToken(ctx, alice.ID, TokenSecond, "", time.Hour)
	session, _ := s.CreateSession(ctx, alice.ID)

	if _, err := s.RecoveryCodeUser(ctx, "bob", codes[0]); !errors.Is(err, ErrNotFound) {
		t.Errorf("bob with a code of alice: %v", err)
	}
	if user, err := s.RecoveryCodeUser(ctx, "ALICE", " "+codes[0][:9]+codes[0][10:]); err != nil || user.ID != alice.ID {
		t.Errorf("got %+v, %v", user, err)
	}
	if _, err := s.ResetPassword(ctx, "", bob.ID, codes[0], "new"); !errors.Is(err, ErrNotFound) {
		t.Errorf("bob with a code of alice: %v", err)
	}
	if user, err := s.ResetPassword(ctx, "", alice.ID, codes[0], "by code"); err != nil || user.Username != "alice" {
		t.Errorf("got %+v, %v", user, err)
	}
	if user, _ := s.UserByName(ctx, "alice"); user.Password != "by code" {
		t.Errorf("password %q", user.Password)
	}
	if _, err := s.ResetPassword(ctx, "", alice.ID, codes[0], "again"); !errors.Is(err, ErrNotFound) {
		t.Errorf("the same code again: %v", err)
	}
	// Everything that the old password opened has ended.
	if _, err := s.SessionUser(ctx, session); !errors.Is(err, ErrNotFound) {
		t.Error("the session goes on")
	}
	for kind, secret := range map[string]string{TokenReset: link, TokenSecond: pending} {
		if _, _, err := s.Token(ctx, secret, kind); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s token is still valid", kind)
		}
	}

	link, _ = s.CreateToken(ctx, bob.ID, TokenReset, "", time.Hour)
	if user, err := s.ResetPassword(ctx, link, 0, "", "by link"); err != nil || user.Username != "bob" {
		t.Errorf("got %+v, %v", user, err)
	}
	if _, err := s.ResetPassword(ctx, link, 0, "", "again"); !errors.Is(err, ErrNotFound) {
		t.Errorf("the same link again: %v", err)
	}

	if err := s.UseRecoveryCode(ctx, alice.ID, codes[1]); err != nil {
		t.Error(err)
	}
	if err := s.UseRecoveryCode(ctx, alice.ID, codes[1]); !errors.Is(err, ErrNotFound) {
		t.Errorf("used twice: %v", err)
	}
	if security, _ := s.Security(ctx, alice.ID); security.RecoveryCodes != auth.RecoveryCodes-2 || !security.Recoverable() || security.SecondStep() {
		t.Errorf("got %+v", security)
	}
	s.NewRecoveryCodes(ctx, alice.ID, false)
	if err := s.UseRecoveryCode(ctx, alice.ID, codes[2]); !errors.Is(err, ErrNotFound) {
		t.Errorf("an old code works: %v", err)
	}
}

func TestSecondStep(t *testing.T) {
	s, ctx := open(t), t.Context()
	alice, bob := addUser(t, s, "alice"), addUser(t, s, "bob")
	if err := s.SetAuthenticator(ctx, alice.ID, []byte("sealed"), 100); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		period int64
		ok     bool
	}{{100, false}, {99, false}, {101, true}, {101, false}, {100, false}, {103, true}} {
		if err := s.UseAuthenticator(ctx, alice.ID, test.period); (err == nil) != test.ok {
			t.Errorf("period %d: %v", test.period, err)
		}
	}
	for range maxFailures {
		if _, err := s.Authenticator(ctx, alice.ID); err != nil {
			t.Fatal(err)
		}
		s.FailAuthenticator(ctx, alice.ID)
	}
	if _, err := s.Authenticator(ctx, alice.ID); !errors.Is(err, ErrLocked) {
		t.Errorf("after many wrong codes: %v", err)
	}
	if err := s.UseAuthenticator(ctx, alice.ID, 200); err == nil {
		t.Error("a right code opened it after many wrong ones")
	}
	if err := s.SetAuthenticator(ctx, alice.ID, []byte("new"), 200); err != nil {
		t.Error(err)
	}
	if secret, err := s.Authenticator(ctx, alice.ID); err != nil || string(secret) != "new" {
		t.Errorf("got %q, %v", secret, err)
	}

	key := Passkey{Passkey: auth.Passkey{ID: []byte("id"), Key: []byte("key"), Algorithm: -7, Count: 5}, Name: "Phone", Transports: []string{"internal", "hybrid"}}
	if err := s.AddPasskey(ctx, alice.ID, key); err != nil {
		t.Fatal(err)
	}
	if err := s.AddPasskey(ctx, bob.ID, key); !errors.Is(err, ErrTaken) {
		t.Errorf("the same passkey again: %v", err)
	}
	if err := s.UsePasskey(ctx, bob.ID, key.Passkey, 6); !errors.Is(err, ErrNotFound) {
		t.Errorf("used by bob: %v", err)
	}
	if err := s.UsePasskey(ctx, alice.ID, key.Passkey, 6); err != nil {
		t.Error(err)
	}
	if err := s.UsePasskey(ctx, alice.ID, key.Passkey, 7); !errors.Is(err, ErrNotFound) {
		t.Errorf("used by two at once: %v", err)
	}
	security, err := s.Security(ctx, alice.ID)
	if err != nil || !security.Authenticator || !security.SecondStep() || len(security.Passkeys) != 1 {
		t.Fatalf("got %+v, %v", security, err)
	}
	if got := security.Passkeys[0]; got.Count != 6 || got.Name != "Phone" || !slices.Equal(got.Transports, key.Transports) || got.UsedAt.IsZero() || string(got.Key) != "key" {
		t.Errorf("got %+v", got)
	}
	for i := range MaxPasskeys {
		key.ID = []byte{byte(i)}
		if err := s.AddPasskey(ctx, alice.ID, key); errors.Is(err, ErrQuota) != (i == MaxPasskeys-1) {
			t.Errorf("passkey %d: %v", i+2, err)
		}
	}
	if err := s.RemovePasskey(ctx, bob.ID, []byte("id")); !errors.Is(err, ErrNotFound) {
		t.Errorf("removed by bob: %v", err)
	}
	if err := s.RemovePasskey(ctx, alice.ID, []byte("id")); err != nil {
		t.Error(err)
	}
	if err := s.RemoveSecondStep(ctx, alice.ID); err != nil {
		t.Error(err)
	}
	if security, _ := s.Security(ctx, alice.ID); security.SecondStep() {
		t.Errorf("still on: %+v", security)
	}

	// Nothing stays when the account goes.
	s.SetAuthenticator(ctx, alice.ID, []byte("x"), 1)
	s.NewRecoveryCodes(ctx, alice.ID, false)
	s.AddPasskey(ctx, alice.ID, key)
	s.CreateToken(ctx, alice.ID, TokenReset, "", time.Hour)
	if _, err := s.DeleteUser(ctx, alice.ID); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"authenticators", "recovery_codes", "passkeys", "tokens", "emails"} {
		var count int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&count); err != nil || count != 0 {
			t.Errorf("%s has %d rows left, %v", table, count, err)
		}
	}
}
