package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// --- Recovery codes --------------------------------------------------------

// RecoveryCodes is how many codes a user gets at once.
const RecoveryCodes = 10

// readable leaves out 0, 1, l and o, which look like others on paper.
var readable = base32.NewEncoding("abcdefghijkmnpqrstuvwxyz23456789").WithPadding(base32.NoPadding)

// NewRecoveryCode returns 80 random bits to write down, such as
// "k7mq-2fxa-9hde-w4pz". That is far too many to guess, also for someone who has
// the hash.
func NewRecoveryCode() string {
	raw := make([]byte, 10)
	rand.Read(raw)
	text := readable.EncodeToString(raw)
	return text[:4] + "-" + text[4:8] + "-" + text[8:12] + "-" + text[12:]
}

// CleanCode removes what people add to a code when they type it. Recovery codes are
// hashed in this form.
func CleanCode(code string) string {
	return strings.Map(func(r rune) rune {
		if r == '-' || r == ' ' || r == '\t' || r == '\u00a0' {
			return -1
		}
		return r
	}, strings.ToLower(strings.TrimSpace(code)))
}

// --- Codes from an authenticator app ---------------------------------------

// The settings that all apps know (RFC 6238). SHA-1 is not a weakness here: the code
// is a keyed hash, cut to six digits.
const (
	totpPeriod = 30
	totpSize   = 20
)

// NewTOTPSecret returns the secret that an authenticator app shares with this server.
func NewTOTPSecret() []byte {
	secret := make([]byte, totpSize)
	rand.Read(secret)
	return secret
}

// TOTPText is the secret in the form that people can type into an app.
func TOTPText(secret []byte) string {
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(secret)
}

// TOTPLink is the address that an app reads from a QR code.
func TOTPLink(secret []byte, issuer, account string) string {
	query := url.Values{"secret": {TOTPText(secret)}, "issuer": {issuer}, "algorithm": {"SHA1"}, "digits": {"6"}, "period": {fmt.Sprint(totpPeriod)}}
	account = strings.ReplaceAll(account, ":", " ") // which separates it from the issuer
	// Some apps show a plus sign where a space is meant.
	return "otpauth://totp/" + url.PathEscape(issuer) + ":" + url.PathEscape(account) + "?" + strings.ReplaceAll(query.Encode(), "+", "%20")
}

// CheckTOTP reports whether code is right at this time, give or take half a minute
// for clocks that are off, and which period it belongs to. The caller has to refuse
// periods that were used before.
func CheckTOTP(secret []byte, code string, now time.Time) (period int64, ok bool) {
	code = CleanCode(code)
	current := now.Unix() / totpPeriod
	for _, at := range []int64{current, current - 1, current + 1} {
		if subtle.ConstantTimeCompare([]byte(totp(secret, at)), []byte(code)) == 1 {
			period, ok = at, true
		}
	}
	return period, ok
}

func totp(secret []byte, period int64) string {
	mac := hmac.New(sha1.New, secret)
	binary.Write(mac, binary.BigEndian, period)
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 15
	return fmt.Sprintf("%06d", binary.BigEndian.Uint32(sum[offset:])&0x7fffffff%1_000_000)
}
