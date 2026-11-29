package ton

import (
	"testing"

	"github.com/xssnick/tonutils-go/address"
)

func TestNFTTransferBodyRoundTrip(t *testing.T) {
	newOwner := address.NewAddress(0, 0, bytes32(0x11))
	response := address.NewAddress(0, 0, bytes32(0x22))
	body, err := BuildNFTTransferBody(7, newOwner, response, 50_000_000)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	got, err := ParseNFTTransferBody(body)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if got.QueryID != 7 || got.NewOwner.String() != newOwner.String() || got.ResponseDest.String() != response.String() || got.ForwardAmount != 50_000_000 {
		t.Fatalf("unexpected %+v", got)
	}
}

func TestNFTTransferBodyNoResponseDest(t *testing.T) {
	newOwner := address.NewAddress(0, 0, bytes32(0x33))
	body, err := BuildNFTTransferBody(1, newOwner, nil, 1)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	got, err := ParseNFTTransferBody(body)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if got.NewOwner.String() != newOwner.String() {
		t.Fatalf("new owner = %v", got.NewOwner)
	}
}

func TestParseNFTTransferRejectsForeign(t *testing.T) {
	if _, err := ParseNFTTransferBody(nil); err == nil {
		t.Fatal("nil accepted")
	}
}

func bytes32(seed byte) []byte {
	b := make([]byte, 32)
	for i := range b {
		b[i] = seed + byte(i)
	}
	return b
}
