package web

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/pcmerc/extractor-tractor/internal/auth"
	"github.com/pcmerc/extractor-tractor/internal/enginetest"
	"github.com/pcmerc/extractor-tractor/internal/mail"
	"github.com/pcmerc/extractor-tractor/internal/mailtest"
	"github.com/pcmerc/extractor-tractor/internal/store"
)

// device is a passkey in software. It belongs to http://localhost.
type device struct {
	key    *ecdsa.PrivateKey
	id     []byte
	origin string
	count  uint32
}

func newDevice(origin string) *device {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	return &device{key: key, id: []byte("device " + rand.Text()), origin: origin}
}

func (d *device) data(flags byte) []byte {
	site := sha256.Sum256([]byte("localhost"))
	return binary.BigEndian.AppendUint32(append(site[:], flags), d.count)
}

func (d *device) client(kind string, challenge any) auth.Bytes {
	return fmt.Appendf(nil, `{"type":"webauthn.%s","challenge":%q,"origin":%q,"crossOrigin":false}`, kind, challenge, d.origin)
}

func (d *device) create(challenge any) auth.NewPasskey {
	der, _ := x509.MarshalPKIXPublicKey(d.key.Public())
	data := append(d.data(0x41), make([]byte, 16)...)
	data = append(binary.BigEndian.AppendUint16(data, uint16(len(d.id))), d.id...)
	return auth.NewPasskey{ID: d.id, ClientData: d.client("create", challenge), Data: data, Key: der, Algorithm: -7}
}

func (d *device) prove(challenge any) auth.PasskeyProof {
	d.count++
	client, data := d.client("get", challenge), d.data(1)
	hash := sha256.Sum256(client)
	digest := sha256.Sum256(append(append([]byte{}, data...), hash[:]...))
	signature, _ := ecdsa.SignASN1(rand.Reader, d.key, digest[:])
	return auth.PasskeyProof{ID: d.id, ClientData: client, Data: data, Signature: signature}
}

// localhost makes the test server one that can have passkeys, which an IP address
// can't.
func localhost(c *Config) { c.PublicURL = strings.Replace(c.PublicURL, "127.0.0.1", "localhost", 1) }

func startLocalhost(t *testing.T, change func(*Config)) *app {
	a := start(t, enginetest.New(t, enginetest.Works), func(c *Config) {
		localhost(c)
		if change != nil {
			change(c)
		}
	})
	a.url = a.server.origin()
	return a
}

// code is what an authenticator app would show, some periods from now.
func code(t *testing.T, secret any, later int) string {
	t.Helper()
	raw, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret.(string))
	if err != nil {
		t.Fatal(err)
	}
	mac := hmac.New(sha1.New, raw)
	binary.Write(mac, binary.BigEndian, time.Now().Unix()/30+int64(later))
	sum := mac.Sum(nil)
	return fmt.Sprintf("%06d", binary.BigEndian.Uint32(sum[sum[19]&15:])&0x7fffffff%1_000_000)
}

func (c *client) login(name, password string) map[string]any {
	c.app.t.Helper()
	status, reply := c.json("POST", "/api/login", map[string]any{"username": name, "password": password})
	if status != http.StatusOK {
		c.app.t.Fatalf("sign in: %d %v", status, reply)
	}
	return reply
}

func (c *client) signedIn() bool {
	_, info := c.json("GET", "/api/session", nil)
	return info["user"] != ""
}

func TestAuthenticator(t *testing.T) {
	a := startLocalhost(t, nil)
	a.server.signIn = newLimiter(1000, time.Millisecond)
	alice, elsewhere := a.user("alice"), a.client()
	elsewhere.login("alice", password)

	if status, _ := alice.json("POST", "/api/account/authenticator/start", map[string]any{"password": "wrong"}); status != http.StatusForbidden {
		t.Errorf("without the password: got %d", status)
	}
	_, setup := alice.json("POST", "/api/account/authenticator/start", map[string]any{"password": password})
	rows := setup["code"].([]any)
	if link, err := url.Parse(setup["link"].(string)); err != nil || link.Query().Get("secret") != setup["secret"] || !strings.HasPrefix(link.Path, "/Extractor Tractor:alice@localhost ") || len(rows) < 21 || len(rows[0].(string)) != len(rows) {
		t.Errorf("got %v", setup)
	}
	wrong := map[string]any{"token": setup["token"], "code": code(t, setup["secret"], 100)}
	if status, _ := alice.json("POST", "/api/account/authenticator", wrong); status != http.StatusBadRequest {
		t.Errorf("wrong code: got %d", status)
	}
	right := map[string]any{"token": setup["token"], "code": code(t, setup["secret"], -1)}
	if status, _ := a.user("bob").json("POST", "/api/account/authenticator", right); status != http.StatusConflict {
		t.Errorf("bob with the token of alice: got %d", status)
	}
	if reply := a.client().login("alice", password); reply["second"] != nil {
		t.Error("the second step is on before it was finished")
	}
	status, reply := alice.json("POST", "/api/account/authenticator", right)
	codes, _ := reply["codes"].([]any)
	if status != http.StatusOK || len(codes) != auth.RecoveryCodes {
		t.Fatalf("got %d %v", status, reply)
	}
	if elsewhere.signedIn() || !alice.signedIn() {
		t.Error("only sessions from before the second step should end")
	}
	if _, account := alice.json("GET", "/api/account", nil); account["authenticator"] != true || account["recovery_codes"] != float64(auth.RecoveryCodes) {
		t.Errorf("got %v", account)
	}

	// The password alone is no longer enough.
	c := a.client()
	second := func(body map[string]any) (int, any) {
		t.Helper()
		status, reply := c.json("POST", "/api/login/second", body)
		return status, reply["error"]
	}
	if status, _ := second(map[string]any{"code": code(t, setup["secret"], 0)}); status != http.StatusUnauthorized {
		t.Errorf("without a password: got %d", status)
	}
	if reply := c.login("alice", password); reply["user"] != nil || reply["second"].(map[string]any)["authenticator"] != true || reply["second"].(map[string]any)["passkey"] != nil || c.signedIn() {
		t.Fatalf("got %v", reply)
	}
	if status, problem := second(map[string]any{"code": "abcdef"}); status != http.StatusUnauthorized || problem != "wrong" {
		t.Errorf("wrong code: got %d %v", status, problem)
	}
	if status, problem := second(map[string]any{"code": right["code"]}); status != http.StatusUnauthorized || problem != "wrong" {
		t.Errorf("the code from the setup again: got %d %v", status, problem)
	}
	now := code(t, setup["secret"], 0)
	if status, problem := second(map[string]any{"code": now[:3] + " " + now[3:]}); status != http.StatusOK || !c.signedIn() {
		t.Errorf("got %d %v", status, problem)
	}
	if status, problem := second(map[string]any{"code": code(t, setup["secret"], 1)}); status != http.StatusUnauthorized || problem != "again" {
		t.Errorf("a finished sign-in again: got %d %v", status, problem)
	}
	c = a.client()
	c.login("alice", password)
	if status, _ := second(map[string]any{"code": now}); status != http.StatusUnauthorized {
		t.Errorf("a used code: got %d", status)
	}
	if status, _ := second(map[string]any{"code": strings.ToUpper(codes[0].(string))}); status != http.StatusOK {
		t.Errorf("a recovery code: got %d", status)
	}
	c = a.client()
	c.login("alice", password)
	if status, _ := second(map[string]any{"code": codes[0]}); status != http.StatusUnauthorized {
		t.Errorf("a used recovery code: got %d", status)
	}
	// It doesn't go on forever.
	problem := any(nil)
	for range secondAttempts {
		_, problem = second(map[string]any{"code": "x"})
	}
	if problem != "again" {
		t.Errorf("after many attempts: got %v", problem)
	}

	if status, _ := alice.json("POST", "/api/account/authenticator/delete", map[string]any{"password": password}); status != http.StatusNoContent {
		t.Errorf("remove: got %d", status)
	}
	if reply := a.client().login("alice", password); reply["user"] != "alice" {
		t.Errorf("after removing it: got %v", reply)
	}
}

func TestGuessingCodesEnds(t *testing.T) {
	a := startLocalhost(t, nil)
	a.server.signIn, a.server.signInUser = newLimiter(1000, time.Millisecond), newLimiter(1000, time.Millisecond)
	alice := a.user("alice")
	_, setup := alice.json("POST", "/api/account/authenticator/start", map[string]any{"password": password})
	alice.json("POST", "/api/account/authenticator", map[string]any{"token": setup["token"], "code": code(t, setup["secret"], -1)})
	c := a.client()
	c.login("alice", password)
	last := 0
	for range 9 {
		last, _ = c.json("POST", "/api/login/second", map[string]any{"code": "abcdef"})
	}
	if last != http.StatusUnauthorized {
		t.Errorf("got %d", last)
	}
	a.server.codes = newLimiter(1, time.Hour)
	c.login("alice", password)
	c.json("POST", "/api/login/second", map[string]any{"code": "abcdef"})
	if status, _ := c.json("POST", "/api/login/second", map[string]any{"code": code(t, setup["secret"], 0)}); status != http.StatusTooManyRequests {
		t.Errorf("fast guessing: got %d", status)
	}
	user, _ := a.store.UserByName(t.Context(), "alice")
	for range 100 {
		a.store.FailAuthenticator(t.Context(), user.ID)
	}
	a.server.codes = newLimiter(10, time.Second)
	if status, reply := c.json("POST", "/api/login/second", map[string]any{"code": code(t, setup["secret"], 0)}); status != http.StatusForbidden || reply["error"] != "locked" {
		t.Errorf("slow guessing: got %d %v", status, reply)
	}
}

func TestPasskeySignIn(t *testing.T) {
	a := startLocalhost(t, nil)
	a.server.signIn = newLimiter(1000, time.Millisecond)
	alice := a.user("alice")
	begin := func(c *client) map[string]any {
		t.Helper()
		status, reply := c.json("POST", "/api/account/passkeys/start", map[string]any{"password": password})
		if status != http.StatusOK || reply["site"] != "localhost" {
			t.Fatalf("got %d %v", status, reply)
		}
		return reply
	}
	phone := newDevice(a.url)
	asked := begin(alice)
	if status, _ := alice.json("POST", "/api/account/passkeys", map[string]any{"token": asked["token"], "passkey": newDevice("https://evil.example").create(asked["challenge"])}); status != http.StatusBadRequest {
		t.Errorf("from another site: got %d", status)
	}
	if status, _ := alice.json("POST", "/api/account/passkeys", map[string]any{"token": asked["token"], "passkey": phone.create(asked["challenge"])}); status != http.StatusConflict {
		t.Errorf("the same question again: got %d", status)
	}
	asked = begin(alice)
	status, reply := alice.json("POST", "/api/account/passkeys", map[string]any{"token": asked["token"], "name": "My\nphone", "transports": []string{"internal", "carrier pigeon", "hybrid"}, "passkey": phone.create(asked["challenge"])})
	if codes, _ := reply["codes"].([]any); status != http.StatusOK || len(codes) != auth.RecoveryCodes {
		t.Fatalf("got %d %v", status, reply)
	}
	_, account := alice.json("GET", "/api/account", nil)
	saved := account["passkeys"].([]any)[0].(map[string]any)
	if saved["name"] != "My phone" || saved["used_at"] != nil {
		t.Errorf("got %v", saved)
	}
	bob := a.user("bob")
	asked = begin(bob)
	if status, _ := bob.json("POST", "/api/account/passkeys", map[string]any{"token": asked["token"], "passkey": phone.create(asked["challenge"])}); status != http.StatusConflict {
		t.Errorf("the same passkey for bob: got %d", status)
	}

	c := a.client()
	question := func() map[string]any {
		t.Helper()
		return c.login("alice", password)["second"].(map[string]any)["passkey"].(map[string]any)
	}
	asked = question()
	ref := asked["passkeys"].([]any)[0].(map[string]any)
	if ref["id"] != saved["id"] || fmt.Sprint(ref["transports"]) != "[hybrid internal]" || asked["site"] != "localhost" {
		t.Errorf("got %v", asked)
	}
	good := phone.prove(asked["challenge"])
	if status, _ := a.client().json("POST", "/api/login/second", map[string]any{"passkey": good}); status != http.StatusUnauthorized {
		t.Errorf("without a password: got %d", status)
	}
	for name, bad := range map[string]auth.PasskeyProof{
		"another device":   newDevice(a.url).prove(asked["challenge"]),
		"another question": phone.prove("AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"),
		"nothing":          {},
	} {
		if status, _ := c.json("POST", "/api/login/second", map[string]any{"passkey": bad}); status != http.StatusUnauthorized || c.signedIn() {
			t.Errorf("%s: got %d", name, status)
		}
	}
	if status, _ := c.json("POST", "/api/login/second", map[string]any{"passkey": good}); status != http.StatusOK || !c.signedIn() {
		t.Fatalf("got %d", status)
	}
	c = a.client()
	question()
	if status, _ := c.json("POST", "/api/login/second", map[string]any{"passkey": good}); status != http.StatusUnauthorized {
		t.Errorf("an old proof: got %d", status)
	}

	if status, _ := bob.json("POST", "/api/account/passkeys/delete", map[string]any{"password": password, "id": saved["id"]}); status != http.StatusNoContent {
		t.Errorf("bob: got %d", status)
	}
	if question() == nil {
		t.Error("bob removed the passkey of alice")
	}
	alice.json("POST", "/api/account/passkeys/delete", map[string]any{"password": password, "id": saved["id"]})
	if reply := a.client().login("alice", password); reply["user"] != "alice" {
		t.Errorf("after removing it: got %v", reply)
	}
}

func TestPasskeySite(t *testing.T) {
	for address, want := range map[string]*auth.Site{
		"https://Stems.example.com":      {ID: "stems.example.com", Origin: "https://stems.example.com"},
		"https://stems.example.com:443/": {ID: "stems.example.com", Origin: "https://stems.example.com"},
		"https://stems.example.com:8443": {ID: "stems.example.com", Origin: "https://stems.example.com:8443"},
		"http://localhost:80":            {ID: "localhost", Origin: "http://localhost"},
		"http://127.0.0.1:8080":          nil,
		"http://[::1]:8080":              nil,
	} {
		public, _ := url.Parse(address)
		if got := passkeySite(public); (got == nil) != (want == nil) || got != nil && *got != *want {
			t.Errorf("%s: got %+v", address, got)
		}
	}
}

func TestRecoveryCode(t *testing.T) {
	a := startLocalhost(t, nil)
	alice := a.user("alice")
	a.user("bob")
	if _, info := alice.json("GET", "/api/session", nil); info["recoverable"] != false || info["mail"] != false {
		t.Errorf("got %v", info)
	}
	_, reply := alice.json("POST", "/api/account/codes", map[string]any{"password": password})
	codes := reply["codes"].([]any)
	if _, info := alice.json("GET", "/api/session", nil); info["recoverable"] != true {
		t.Errorf("got %v", info)
	}
	c := a.client()
	reset := func(name string, code any, password string) (int, map[string]any) {
		return c.json("POST", "/api/reset", map[string]any{"username": name, "code": code, "password": password})
	}
	const next = "harrow barn accordion"
	missing, reply1 := reset("nobody", codes[0], next)
	wrong, reply2 := reset("bob", codes[0], next)
	if missing != http.StatusUnauthorized || wrong != missing || fmt.Sprint(reply1) != fmt.Sprint(reply2) {
		t.Errorf("recovery reveals which accounts exist: %d %v, %d %v", missing, reply1, wrong, reply2)
	}
	if status, _ := reset("alice", codes[0], "short"); status != http.StatusBadRequest {
		t.Errorf("weak password: got %d", status)
	}
	if status, _ := reset("alice", codes[0], next); status != http.StatusNoContent {
		t.Fatalf("got %d", status)
	}
	if alice.signedIn() || c.signedIn() {
		t.Error("somebody is signed in after the reset")
	}
	if status, _ := reset("alice", codes[0], next); status != http.StatusUnauthorized {
		t.Errorf("a used code: got %d", status)
	}
	if reply := c.login("alice", next); reply["user"] != "alice" {
		t.Errorf("got %v", reply)
	}
	// There is nothing about mail without a mail server.
	if status, _ := c.json("POST", "/api/reset/request", map[string]any{"address": "a@example.com"}); status != http.StatusNotFound {
		t.Errorf("got %d", status)
	}
}

func TestMail(t *testing.T) {
	inbox := mailtest.New(t, nil)
	sender, err := mail.New(mail.Config{Server: "smtp://" + inbox.Address, From: "stems@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	a := startLocalhost(t, func(c *Config) { c.Mail = sender })
	a.server.signIn, a.server.addresses = newLimiter(1000, time.Millisecond), newLimiter(4, time.Hour)
	alice, bob := a.user("alice"), a.user("bob")
	token := regexp.MustCompile(regexp.QuoteMeta(a.url) + `/#/(email|reset)/([\w-]{43})\n`)
	find := func(number int, kind string) string {
		t.Helper()
		message := inbox.Wait(t, number)
		match := token.FindStringSubmatch(message.Text)
		if match == nil || match[1] != kind {
			t.Fatalf("message %d: %+v", number, message)
		}
		return match[2]
	}
	set := func(c *client, address, password string) int {
		status, _ := c.json("POST", "/api/account/email", map[string]any{"address": address, "password": password})
		return status
	}
	if status := set(alice, "band@example.com", "wrong"); status != http.StatusForbidden {
		t.Errorf("without the password: got %d", status)
	}
	if status := set(alice, "band@example.com\r\nBcc: x@example.com", password); status != http.StatusBadRequest {
		t.Errorf("two lines: got %d", status)
	}
	request := func(address string) int {
		status, _ := a.client().json("POST", "/api/reset/request", map[string]any{"address": address})
		return status
	}

	set(alice, "band@example.com", password)
	link := find(1, "email")
	if _, account := alice.json("GET", "/api/account", nil); account["email"] != "" || account["mail"] != true {
		t.Errorf("before confirming: got %v", account)
	}
	c := a.client() // the mail may be opened on another device
	if _, reply := c.json("POST", "/api/email/check", map[string]any{"token": link}); reply["user"] != "alice" || reply["address"] != "band@example.com" {
		t.Errorf("got %v", reply)
	}
	if status, _ := c.json("POST", "/api/reset/check", map[string]any{"token": link}); status != http.StatusNotFound {
		t.Errorf("a link for an address was taken for one to a new password: %d", status)
	}
	if status, _ := c.json("POST", "/api/email/confirm", map[string]any{"token": link}); status != http.StatusNoContent || c.signedIn() {
		t.Errorf("got %d", status)
	}
	if status, _ := c.json("POST", "/api/email/confirm", map[string]any{"token": link}); status != http.StatusNotFound {
		t.Errorf("again: got %d", status)
	}
	set(bob, "band@example.com", password)
	c.json("POST", "/api/email/confirm", map[string]any{"token": find(2, "email")})

	if status := request("nobody@example.com"); status != http.StatusNoContent {
		t.Errorf("unknown address: got %d", status)
	}
	if status := request("BAND@example.com"); status != http.StatusNoContent {
		t.Errorf("got %d", status)
	}
	find(3, "reset")
	message := inbox.Wait(t, 3)
	links := token.FindAllStringSubmatch(message.Text, -1)
	if message.To != "BAND@example.com" || len(links) != 2 || !strings.Contains(message.Text, "\nalice:\n"+links[0][0]) || !strings.Contains(message.Text, "\nbob:\n"+links[1][0]) {
		t.Fatalf("got %+v", message)
	}
	if _, reply := c.json("POST", "/api/reset/check", map[string]any{"token": links[0][2]}); reply["user"] != "alice" {
		t.Errorf("got %v", reply)
	}
	const next = "harrow barn accordion"
	if status, _ := c.json("POST", "/api/reset", map[string]any{"token": links[0][2], "password": next}); status != http.StatusNoContent {
		t.Errorf("got %d", status)
	}
	if status, _ := c.json("POST", "/api/reset", map[string]any{"token": links[0][2], "password": next}); status != http.StatusNotFound {
		t.Errorf("again: got %d", status)
	}
	if got := inbox.Wait(t, 4); !strings.Contains(got.Text, "was changed with a link") || token.MatchString(got.Text) {
		t.Errorf("got %+v", got)
	}
	if alice.signedIn() || !bob.signedIn() {
		t.Error("only alice should be signed out")
	}

	// A link doesn't replace the second step.
	alice.login("alice", next)
	_, setup := alice.json("POST", "/api/account/authenticator/start", map[string]any{"password": next})
	alice.json("POST", "/api/account/authenticator", map[string]any{"token": setup["token"], "code": code(t, setup["secret"], 0)})
	inbox.Wait(t, 5)
	request("band@example.com")
	links = token.FindAllStringSubmatch(inbox.Wait(t, 6).Text, -1)
	c.json("POST", "/api/reset", map[string]any{"token": links[0][2], "password": password})
	if reply := c.login("alice", password); reply["second"] == nil || c.signedIn() {
		t.Errorf("after a reset: %v", reply)
	}
	inbox.Wait(t, 7)

	// Nobody can flood a mailbox.
	if status := request("band@example.com"); status != http.StatusNoContent {
		t.Errorf("got %d", status)
	}
	time.Sleep(300 * time.Millisecond)
	if got := inbox.Messages(); len(got) != 7 {
		t.Errorf("%d messages: %+v", len(got), got[7:])
	}

	// A changed address is news for the old one.
	set(bob, "bob@example.com", password)
	c.json("POST", "/api/email/confirm", map[string]any{"token": find(8, "email")})
	if got := inbox.Wait(t, 9); got.To != "band@example.com" || !strings.Contains(got.Text, "another e-mail address") || strings.Contains(got.Text, "bob@") {
		t.Errorf("got %+v", got)
	}
	if status, _ := bob.json("POST", "/api/account/email/delete", map[string]any{"password": password}); status != http.StatusNoContent {
		t.Errorf("remove: got %d", status)
	}
	if got := inbox.Wait(t, 10); got.To != "bob@example.com" {
		t.Errorf("got %+v", got)
	}
	if _, account := bob.json("GET", "/api/account", nil); account["email"] != "" {
		t.Errorf("got %v", account)
	}
}

func TestSecretsAreEncrypted(t *testing.T) {
	a := startLocalhost(t, nil)
	alice := a.user("alice")
	_, setup := alice.json("POST", "/api/account/authenticator/start", map[string]any{"password": password})
	alice.json("POST", "/api/account/authenticator", map[string]any{"token": setup["token"], "code": code(t, setup["secret"], 0)})
	alice2, _ := a.store.UserByName(t.Context(), "alice")
	raw, _ := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(setup["secret"].(string))
	sealed, err := a.store.Authenticator(t.Context(), alice2.ID)
	if err != nil || strings.Contains(string(sealed), string(raw)) {
		t.Errorf("%x, %v", sealed, err)
	}
	if _, err := a.server.secrets.Open(nil, nil, sealed, authenticatorOf(store.User{ID: alice2.ID + 1, CreatedAt: alice2.CreatedAt})); err == nil {
		t.Error("it can be moved to another account")
	}
}
