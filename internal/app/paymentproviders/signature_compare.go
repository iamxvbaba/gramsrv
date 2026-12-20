package paymentproviders

import (
	"crypto/subtle"
	"strings"
)

// constantTimeEqualFold compares two ASCII signature strings case-insensitively
// without short-circuiting on the first differing byte. Signature checks are
// reachable from unauthenticated webhooks, so a timing oracle on the
// comparison is avoidable side-channel exposure.
func constantTimeEqualFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(strings.ToLower(a)), []byte(strings.ToLower(b))) == 1
}
