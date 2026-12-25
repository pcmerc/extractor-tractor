package httpx

import "testing"

func TestCheckURL(t *testing.T) {
	for raw, ok := range map[string]bool{
		"https://gpu.example.com":        true,
		"https://gpu.example.com:9443/x": true,
		"http://127.0.0.1:9000":          true,
		"http://[::1]:9000":              true,
		"http://localhost:9000":          true,
		"http://gpu.example.com":         false,
		"http://localhost.example.com":   false,
		"ftp://gpu.example.com":          false,
		"file:///etc/passwd":             false,
		"https://user:pw@example.com":    false,
		"gpu.example.com":                false,
	} {
		if _, err := CheckURL(raw, false); (err == nil) != ok {
			t.Errorf("%s: got %v, want ok=%v", raw, err, ok)
		}
	}
	if _, err := CheckURL("http://engine:9000", true); err != nil {
		t.Error(err)
	}
}
