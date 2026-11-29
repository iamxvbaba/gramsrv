package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// StartingGrantKind identifies one independently locked one-time starting
// balance. The Stars ledger and the internal TON ledger are separate ledgers,
// so each is claimed and deduplicated on its own.
type StartingGrantKind string

const (
	StartingGrantKindStars StartingGrantKind = "stars"
	StartingGrantKindTON   StartingGrantKind = "ton"
)

// StartingGrantFingerprint derives the stable device fingerprint used to lock a
// one-time starting grant to a single account per signup client. It hashes the
// same tuple the admin "accounts sharing a device" report groups by: the client
// IP plus the initConnection device tuple (device_model + system_version +
// platform). Hashing keeps raw client IPs out of the claim table.
//
// An all-empty tuple returns "" so callers without client metadata (bots,
// tests, legacy paths) keep the previous per-account grant behavior.
func StartingGrantFingerprint(auth Authorization) string {
	parts := [4]string{
		strings.TrimSpace(auth.IP),
		strings.TrimSpace(auth.DeviceModel),
		strings.TrimSpace(auth.SystemVersion),
		strings.TrimSpace(auth.Platform),
	}
	empty := true
	for _, p := range parts {
		if p != "" {
			empty = false
			break
		}
	}
	if empty {
		return ""
	}
	sum := sha256.Sum256([]byte(strings.Join(parts[:], "\x00")))
	return hex.EncodeToString(sum[:])
}
