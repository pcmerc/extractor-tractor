package auth

import (
	"net/url"
	"regexp"
	"testing"
	"time"
)

func TestRecoveryCodes(t *testing.T) {
	code := NewRecoveryCode()
	if !regexp.MustCompile(`^([a-km-np-z2-9]{4}-){3}[a-km-np-z2-9]{4}$`).MatchString(code) {
		t.Errorf("got %q", code)
	}
	if NewRecoveryCode() == code {
		t.Error("codes repeat")
	}
	if got := CleanCode(" ABCD-efgh ijkm--np23\n"); got != "abcdefghijkmnp23" {
		t.Errorf("got %q", got)
	}
}

// From RFC 6238, appendix B, cut to six digits.
func TestTOTP(t *testing.T) {
	secret := []byte("12345678901234567890")
	for at, code := range map[int64]string{59: "287082", 1111111109: "081804", 1111111111: "050471", 1234567890: "005924", 2000000000: "279037", 20000000000: "353130"} {
		for _, late := range []int64{-30, 0, 30} {
			if period, ok := CheckTOTP(secret, code[:3]+" "+code[3:], time.Unix(at+late, 0)); !ok || period != at/30 {
				t.Errorf("%s, %ds later: got %d, %v", code, late, period, ok)
			}
		}
		for _, late := range []int64{-90, 90} {
			if _, ok := CheckTOTP(secret, code, time.Unix(at+late, 0)); ok {
				t.Errorf("%s was accepted %ds later", code, late)
			}
		}
	}
	for _, code := range []string{"", "000000", "28708", "2870822", "２８７０８２"} {
		if _, ok := CheckTOTP(secret, code, time.Unix(59, 0)); ok {
			t.Errorf("%q was accepted", code)
		}
	}
}

func TestTOTPLink(t *testing.T) {
	link, err := url.Parse(TOTPLink([]byte("12345678901234567890"), "Extractor Tractor", "anna@stems.example.com:8443"))
	if err != nil {
		t.Fatal(err)
	}
	if link.Scheme != "otpauth" || link.Host != "totp" || link.Path != "/Extractor Tractor:anna@stems.example.com 8443" ||
		link.Query().Get("secret") != "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ" || link.Query().Get("issuer") != "Extractor Tractor" {
		t.Errorf("got %s", link)
	}
}
