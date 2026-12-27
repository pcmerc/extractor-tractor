package auth

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"testing"
)

var testSite = Site{ID: "stems.example.com", Origin: "https://stems.example.com"}

func clientData(kind string, challenge []byte, origin, more string) []byte {
	return fmt.Appendf(nil, `{"type":%q,"challenge":%q,"origin":%q%s}`, kind, base64.RawURLEncoding.EncodeToString(challenge), origin, more)
}

func deviceData(site string, flags byte, count uint32, id []byte) []byte {
	hash := sha256.Sum256([]byte(site))
	data := binary.BigEndian.AppendUint32(append(hash[:], flags), count)
	if id != nil {
		data = append(data, make([]byte, 16)...)
		data = append(binary.BigEndian.AppendUint16(data, uint16(len(id))), id...)
		data = append(data, 0xa5, 1, 2) // the key again in another form, which isn't read
	}
	return data
}

func TestPasskeys(t *testing.T) {
	ec, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	_, ed, _ := ed25519.GenerateKey(rand.Reader)
	rs, _ := rsa.GenerateKey(rand.Reader, 2048)
	id, challenge := []byte("credential"), []byte("0123456789abcdef0123456789abcdef")
	for algorithm, private := range map[int64]crypto.Signer{-7: ec, -8: ed, -257: rs} {
		der, _ := x509.MarshalPKIXPublicKey(private.Public())
		made := NewPasskey{ID: id, ClientData: clientData("webauthn.create", challenge, testSite.Origin, ""), Data: deviceData(testSite.ID, 0x41, 3, id), Key: der, Algorithm: algorithm}
		key, err := testSite.Create(challenge, made)
		if err != nil || key.Count != 3 {
			t.Fatalf("%d: %+v, %v", algorithm, key, err)
		}
		sign := func(client, data []byte) PasskeyProof {
			hash := sha256.Sum256(client)
			message, options := append(append([]byte{}, data...), hash[:]...), crypto.SignerOpts(crypto.SHA256)
			if algorithm == -8 {
				options = crypto.Hash(0)
			} else {
				digest := sha256.Sum256(message)
				message = digest[:]
			}
			signature, err := private.Sign(rand.Reader, message, options)
			if err != nil {
				t.Fatal(err)
			}
			return PasskeyProof{ID: id, ClientData: client, Data: data, Signature: signature}
		}
		client, device := clientData("webauthn.get", challenge, testSite.Origin, `,"crossOrigin":false,"new":[1]`), deviceData(testSite.ID, 1, 4, nil)
		good := sign(client, device)
		if count, err := testSite.Verify(challenge, key, good); err != nil || count != 4 {
			t.Errorf("%d: got %d, %v", algorithm, count, err)
		}
		tampered := good
		tampered.Signature = append([]byte{}, good.Signature...)
		tampered.Signature[len(tampered.Signature)-1] ^= 1
		later := good
		later.Data = deviceData(testSite.ID, 1, 5, nil)
		for name, bad := range map[string]PasskeyProof{
			"changed signature": tampered,
			"changed data":      later,
			"no signature":      {ID: id, ClientData: client, Data: device},
			"other question":    sign(clientData("webauthn.get", []byte("another 0123456789"), testSite.Origin, ""), device),
			"other site":        sign(clientData("webauthn.get", challenge, "https://evil.example", ""), device),
			"inside a frame":    sign(clientData("webauthn.get", challenge, testSite.Origin, `,"crossOrigin":true`), device),
			"creation":          sign(clientData("webauthn.create", challenge, testSite.Origin, ""), device),
			"key of other site": sign(client, deviceData("evil.example", 1, 4, nil)),
			"nobody there":      sign(client, deviceData(testSite.ID, 0, 4, nil)),
			"a copy":            sign(client, deviceData(testSite.ID, 1, 3, nil)),
			"count of zero":     sign(client, deviceData(testSite.ID, 1, 0, nil)),
			"short":             sign(client, device[:36]),
			"garbage":           sign([]byte("{"), device),
		} {
			if _, err := testSite.Verify(challenge, key, bad); err == nil {
				t.Errorf("%d: %s was accepted", algorithm, name)
			}
		}
		if _, err := testSite.Verify(nil, key, sign(clientData("webauthn.get", nil, testSite.Origin, ""), device)); err == nil {
			t.Error("an empty challenge was accepted")
		}
		// Many devices don't count.
		key.Count = 0
		if _, err := testSite.Verify(challenge, key, sign(client, deviceData(testSite.ID, 1, 0, nil))); err != nil {
			t.Errorf("%d: without a count: %v", algorithm, err)
		}

		for name, change := range map[string]func(*NewPasskey){
			"other ID":        func(k *NewPasskey) { k.ID = Bytes("another") },
			"no key in it":    func(k *NewPasskey) { k.Data = deviceData(testSite.ID, 1, 0, nil) },
			"cut off":         func(k *NewPasskey) { k.Data = k.Data[:58] },
			"no ID":           func(k *NewPasskey) { k.ID, k.Data = nil, deviceData(testSite.ID, 0x41, 0, []byte{}) },
			"wrong algorithm": func(k *NewPasskey) { k.Algorithm = -37 },
			"no public key":   func(k *NewPasskey) { k.Key = nil },
			"a proof":         func(k *NewPasskey) { k.ClientData = client },
		} {
			bad := made
			change(&bad)
			if _, err := testSite.Create(challenge, bad); err == nil {
				t.Errorf("%d: created with %s", algorithm, name)
			}
		}
	}
	weak, _ := ecdsa.GenerateKey(elliptic.P224(), rand.Reader)
	der, _ := x509.MarshalPKIXPublicKey(weak.Public())
	if _, err := publicKey(der, -7); err == nil {
		t.Error("a key on another curve was accepted")
	}
}

func TestBytes(t *testing.T) {
	var got struct{ A Bytes }
	if err := json.Unmarshal([]byte(`{"A":"-_8"}`), &got); err != nil || string(got.A) != "\xfb\xff" {
		t.Errorf("got %x, %v", got.A, err)
	}
	if data, _ := json.Marshal(got); string(data) != `{"A":"-_8"}` {
		t.Errorf("got %s", data)
	}
	if json.Unmarshal([]byte(`{"A":"+/8="}`), &got) == nil {
		t.Error("other base64 was accepted")
	}
}
