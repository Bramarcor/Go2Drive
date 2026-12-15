package update

import (
	"crypto/ed25519"
	"encoding/base64"
	"fmt"
)

// publicKeyBase64 is the pinned Ed25519 public key used to authenticate the
// update manifest (stable.json) and its detached signature (stable.json.sig).
// The matching private key never lives in the repository.
// Kept as a var (not const) so E2E builds can inject a test key with -ldflags -X.
var publicKeyBase64 = "0/UmcY/lJnhMs/liHBmyKwoF0pqmIWgxuR+mjybpj5M="

// PublicKey is the decoded Ed25519 public key embedded in the binary.
var PublicKey = mustPublicKey(publicKeyBase64)

func mustPublicKey(encoded string) ed25519.PublicKey {
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		panic(fmt.Sprintf("update: invalid embedded public key: %v", err))
	}
	if len(raw) != ed25519.PublicKeySize {
		panic(fmt.Sprintf("update: embedded public key has length %d, want %d", len(raw), ed25519.PublicKeySize))
	}
	return ed25519.PublicKey(raw)
}
