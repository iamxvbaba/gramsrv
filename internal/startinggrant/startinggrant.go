// Package startinggrant holds the server-side device lock shared by the
// one-time starting balances (Stars and the internal TON ledger).
//
// The lock keys on the client IP observed by the server -- never on the
// client-declared initConnection device tuple, which any client can vary per
// signup. The IP is recorded per account at signup and hashed with a
// server-side pepper to form the one-time claim, so a database dump cannot
// enumerate the (low-entropy) address space offline.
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

// NormalizeIP returns a canonical, comparable form of a client IP, or "" when
// there is no usable address. Canonicalization keeps different textual
// spellings of the same address (IPv6 in particular) from producing different
// claims.
func NormalizeIP(ip string) string {
	ip = strings.TrimSpace(ip)
	if ip == "" {
		return ""
	}
	if parsed := net.ParseIP(ip); parsed != nil {
		return parsed.String()
	}
	return ip
}

// Fingerprint is the keyed one-time claim value for kind + ip. It requires a
// non-empty pepper and a non-empty IP; otherwise it returns "" and the caller
// must skip the lock. The server always configures a pepper, so "" only occurs
// for accounts with no observed address (bots, legacy rows, tests).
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
