// Package startinggrant holds the server-side address lock shared by the
// one-time starting balances (Stars and the internal TON ledger).
//
// The lock keys on the client address the server observed at signup -- never on
// the client-declared initConnection device tuple, which any client can vary per
// signup. IPv4 is keyed on the host address; IPv6 is reduced to its /64, because
// a subscriber controls the whole /64 and could otherwise mint a fresh host per
// signup for free. The address is recorded per account and hashed with a
// server-side pepper to form the claim key, so a database dump cannot enumerate
// the (low-entropy) address space offline.
package startinggrant

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Kind identifies one independently locked one-time starting balance. The
// Stars ledger and the internal TON ledger are separate ledgers, so each is
// claimed on its own.
type Kind string

const (
	KindStars Kind = "stars"
	KindTON   Kind = "ton"
)

// PepperBytes is the length of the server-side HMAC pepper.
const PepperBytes = 32

// Lock is the configured one-time starting-grant policy for one ledger: a
// server-side pepper plus a rolling per-address budget.
//
// A nil Lock, an empty pepper, a non-positive MaxPerAddress or a non-positive
// Window disables the lock (no restriction), which is how narrow tests and
// operators who want the old behavior turn it off.
type Lock struct {
	// Pepper keys the address hash; it must be a persistent server-side secret.
	Pepper []byte
	// MaxPerAddress is how many grants one address may receive per Window.
	MaxPerAddress int
	// Window is the rolling period MaxPerAddress applies to.
	Window time.Duration
}

// Enabled reports whether the lock is active.
func (l *Lock) Enabled() bool {
	return l != nil && len(l.Pepper) > 0 && l.MaxPerAddress > 0 && l.Window > 0
}

// Fingerprint is the keyed claim value for kind + address, or "" when the lock
// is disabled or the address is unusable (callers then skip the lock).
func (l *Lock) Fingerprint(kind Kind, ip string) string {
	if !l.Enabled() {
		return ""
	}
	return Fingerprint(l.Pepper, kind, ip)
}

// NormalizeIP returns the comparable lock key for a client address: the host
// address for IPv4, the /64 network for IPv6, or "" when there is no usable,
// parseable address. The /64 reduction is deliberately coarse -- a subscriber
// controls the whole prefix -- and canonical output keeps different textual
// spellings of the same network from producing different keys.
func NormalizeIP(ip string) string {
	ip = strings.TrimSpace(ip)
	if ip == "" {
		return ""
	}
	parsed := net.ParseIP(ip)
	if parsed == nil {
		return ""
	}
	if v4 := parsed.To4(); v4 != nil {
		return v4.String()
	}
	v6 := parsed.To16()
	if v6 == nil {
		return ""
	}
	var masked [net.IPv6len]byte
	copy(masked[:8], v6[:8]) // keep the /64 prefix, zero the host part
	return net.IP(masked[:]).String()
}

// Fingerprint is the keyed one-time claim value for kind + address. It requires
// a non-empty pepper and a non-empty address; otherwise it returns "" and the
// caller must skip the lock.
func Fingerprint(pepper []byte, kind Kind, ip string) string {
	ip = NormalizeIP(ip)
	if len(pepper) == 0 || ip == "" {
		return ""
	}
	mac := hmac.New(sha256.New, pepper)
	mac.Write([]byte(kind))
	mac.Write([]byte{0})
	mac.Write([]byte(ip))
	return hex.EncodeToString(mac.Sum(nil))
}

// LoadOrGeneratePepper reads the raw PepperBytes-byte HMAC pepper from path,
// generating and persisting a new random one when the file does not exist yet
// (the same "works out of the box, no manual step" pattern as the server RSA
// key and the donations wallet key). Losing the file merely resets the lock: it
// never makes stored data unreadable.
func LoadOrGeneratePepper(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		if len(data) != PepperBytes {
			return nil, fmt.Errorf("starting grant pepper %q is %d bytes, want %d", path, len(data), PepperBytes)
		}
		return data, nil
	case errors.Is(err, os.ErrNotExist):
	default:
		return nil, fmt.Errorf("read starting grant pepper %q: %w", path, err)
	}
	pepper := make([]byte, PepperBytes)
	if _, err := rand.Read(pepper); err != nil {
		return nil, fmt.Errorf("generate starting grant pepper: %w", err)
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("create starting grant pepper dir %q: %w", dir, err)
		}
	}
	if err := os.WriteFile(path, pepper, 0o600); err != nil {
		return nil, fmt.Errorf("write starting grant pepper %q: %w", path, err)
	}
	return pepper, nil
}
