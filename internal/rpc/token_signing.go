package rpc

import (
	"crypto/rand"
	"crypto/sha256"
	"strings"
)

// newTokenSigningKey derives a 32-byte HMAC key from configured secret material.
// An empty secret falls back to a per-process random key, which keeps
// single-instance deployments working while callers that need cross-replica
// validation configure the corresponding TELESRV_*_TOKEN_SECRET setting.
func newTokenSigningKey(secret string) []byte {
	if secret = strings.TrimSpace(secret); secret != "" {
		sum := sha256.Sum256([]byte(secret))
		return sum[:]
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil
	}
	return key
}
