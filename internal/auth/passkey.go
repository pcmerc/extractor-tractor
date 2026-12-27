package auth

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
)

// Passkeys are key pairs in a phone, a computer or a security key, and in the browser
// belong to one site (WebAuthn). Only what this program needs is here: it doesn't ask
// which maker a device is from, so there are no certificates to check.

// Bytes is binary data that JSON has as base64 for URLs.
type Bytes []byte

func (b Bytes) MarshalText() ([]byte, error) {
	return base64.RawURLEncoding.AppendEncode(nil, b), nil
}

func (b *Bytes) UnmarshalText(text []byte) (err error) {
	*b, err = base64.RawURLEncoding.AppendDecode(nil, text)
	return err
}

// Site is where passkeys are used.
type Site struct {
	ID     string // the host name, without a port
	Origin string // such as https://stems.example.com
}

// Passkey is the public half.
type Passkey struct {
	ID        []byte
	Key       []byte // PKIX, ASN.1 DER
	Algorithm int64  // as COSE numbers them
	Count     uint32 // how often the device has used it, or 0 if it doesn't count
}

// PasskeyAlgorithms are those that this program can check, the best first.
var PasskeyAlgorithms = []int64{-7, -8, -257} // ES256, EdDSA, RS256

// NewPasskey is what the browser sends after creating a passkey.
type NewPasskey struct {
	ID         Bytes `json:"id"`
	ClientData Bytes `json:"client_data"`
	Data       Bytes `json:"data"` // from the authenticator
	Key        Bytes `json:"key"`
	Algorithm  int64 `json:"algorithm"`
}

// PasskeyProof is what the browser sends to show that it has a passkey.
type PasskeyProof struct {
	ID         Bytes `json:"id"`
	ClientData Bytes `json:"client_data"`
	Data       Bytes `json:"data"`
	Signature  Bytes `json:"signature"`
}

const maxPasskeyID = 1023 // the longest that the standard allows

// Create checks a new passkey that was asked for with this challenge.
func (s Site) Create(challenge []byte, made NewPasskey) (Passkey, error) {
	if err := s.checkClient("webauthn.create", challenge, made.ClientData); err != nil {
		return Passkey{}, err
	}
	count, rest, err := s.checkDevice(made.Data)
	if err != nil {
		return Passkey{}, err
	}
	// The maker of the device (16 bytes), then the ID with its length.
	const attested = 1 << 6
	if made.Data[32]&attested == 0 || len(rest) < 18 {
		return Passkey{}, errors.New("passkey: no key in the answer")
	}
	size := int(binary.BigEndian.Uint16(rest[16:]))
	if size == 0 || size > maxPasskeyID || len(rest) < 18+size || !bytes.Equal(rest[18:18+size], made.ID) {
		return Passkey{}, errors.New("passkey: the IDs differ")
	}
	if _, err := publicKey(made.Key, made.Algorithm); err != nil {
		return Passkey{}, err
	}
	return Passkey{ID: made.ID, Key: made.Key, Algorithm: made.Algorithm, Count: count}, nil
}

// Verify checks that somebody has this passkey now, and returns its new count. A count
// that doesn't go up means that there is a copy, which isn't trusted.
func (s Site) Verify(challenge []byte, key Passkey, proof PasskeyProof) (uint32, error) {
	if err := s.checkClient("webauthn.get", challenge, proof.ClientData); err != nil {
		return 0, err
	}
	count, _, err := s.checkDevice(proof.Data)
	if err != nil {
		return 0, err
	}
	public, err := publicKey(key.Key, key.Algorithm)
	if err != nil {
		return 0, err
	}
	client := sha256.Sum256(proof.ClientData)
	signed := append(bytes.Clone(proof.Data), client[:]...)
	digest := sha256.Sum256(signed)
	valid := false
	switch public := public.(type) {
	case *ecdsa.PublicKey:
		valid = ecdsa.VerifyASN1(public, digest[:], proof.Signature)
	case ed25519.PublicKey:
		valid = ed25519.Verify(public, signed, proof.Signature)
	case *rsa.PublicKey:
		valid = rsa.VerifyPKCS1v15(public, crypto.SHA256, digest[:], proof.Signature) == nil
	}
	if !valid {
		return 0, errors.New("passkey: wrong signature")
	}
	if (count != 0 || key.Count != 0) && count <= key.Count {
		return 0, fmt.Errorf("passkey: used %d times after %d times, so there may be a copy", count, key.Count)
	}
	return count, nil
}

// checkClient checks what the browser says about the request.
func (s Site) checkClient(kind string, challenge, data []byte) error {
	var client struct {
		Type      string `json:"type"`
		Challenge Bytes  `json:"challenge"`
		Origin    string `json:"origin"`
		Cross     bool   `json:"crossOrigin"`
	}
	if err := json.Unmarshal(data, &client); err != nil {
		return errors.New("passkey: unreadable answer")
	}
	switch {
	case client.Type != kind:
		return fmt.Errorf("passkey: got %q instead of %q", client.Type, kind)
	case len(challenge) < 16 || subtle.ConstantTimeCompare(client.Challenge, challenge) != 1:
		return errors.New("passkey: the answer is for another question")
	case client.Origin != s.Origin || client.Cross:
		return fmt.Errorf("passkey: the answer is for %q", client.Origin)
	}
	return nil
}

// checkDevice checks what the device says, and returns its count and the rest.
func (s Site) checkDevice(data []byte) (uint32, []byte, error) {
	site := sha256.Sum256([]byte(s.ID))
	const present = 1 << 0
	switch {
	case len(data) < 37:
		return 0, nil, errors.New("passkey: the answer is too short")
	case !bytes.Equal(data[:32], site[:]):
		return 0, nil, errors.New("passkey: it belongs to another site")
	case data[32]&present == 0:
		return 0, nil, errors.New("passkey: nobody was there")
	}
	return binary.BigEndian.Uint32(data[33:]), data[37:], nil
}

func publicKey(der []byte, algorithm int64) (any, error) {
	key, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return nil, fmt.Errorf("passkey: %w", err)
	}
	fits := false
	switch key := key.(type) {
	case *ecdsa.PublicKey:
		fits = algorithm == -7 && key.Curve == elliptic.P256()
	case ed25519.PublicKey:
		fits = algorithm == -8
	case *rsa.PublicKey:
		fits = algorithm == -257 && key.N.BitLen() >= 2048 && key.N.BitLen() <= 4096
	}
	if !fits {
		return nil, fmt.Errorf("passkey: a key of type %T doesn't fit algorithm %d", key, algorithm)
	}
	return key, nil
}
