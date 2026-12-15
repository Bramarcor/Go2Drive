package update

import (
	"crypto/ed25519"
	"encoding/base64"
	"testing"
)

func TestEmbeddedPublicKeyIsValid(t *testing.T) {
	if len(PublicKey) != ed25519.PublicKeySize {
		t.Fatalf("PublicKey length = %d, want %d", len(PublicKey), ed25519.PublicKeySize)
	}
	raw, err := base64.StdEncoding.DecodeString(publicKeyBase64)
	if err != nil {
		t.Fatalf("embedded public key is not valid base64: %v", err)
	}
	if string(raw) != string(PublicKey) {
		t.Fatal("PublicKey does not match embedded base64 constant")
	}
}
