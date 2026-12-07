package ton

import (
	"fmt"
	"strings"
)

// ABIVersion identifies the message set a configured TON contract speaks.
//
// A TON contract's address and storage layout are immutable, so an address
// always speaks exactly one version. The version is therefore bound to
// configuration, and the opcode sets are disjoint across versions, so a body
// can be classified from its opcode alone. See docs/ton-abi-v2.md.
type ABIVersion uint8

const (
	// ABIV1 is the 2025 legacy ABI (the GiftMarket* "GM.." opcodes).
	ABIV1 ABIVersion = 1
	// ABIV2 is gramsrv's own ABI v2 (the GiftV2* "GV.." opcodes).
	ABIV2 ABIVersion = 2
)

// ParseABIVersion accepts the configuration spelling of a version ("v1"/"v2" or
// "1"/"2", case-insensitively). An empty value defaults to ABIV1 so an
// unconfigured deployment keeps its legacy behaviour.
func ParseABIVersion(raw string) (ABIVersion, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "v1", "1":
		return ABIV1, nil
	case "v2", "2":
		return ABIV2, nil
	default:
		return 0, fmt.Errorf("unknown TON ABI version %q", raw)
	}
}

// String renders the version in its configuration spelling.
func (v ABIVersion) String() string {
	switch v {
	case ABIV1:
		return "v1"
	case ABIV2:
		return "v2"
	default:
		return fmt.Sprintf("v%d", uint8(v))
	}
}
