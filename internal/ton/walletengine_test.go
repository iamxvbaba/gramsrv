package ton

import (
	"crypto/ed25519"
	"testing"

	"github.com/xssnick/tonutils-go/address"
	"github.com/xssnick/tonutils-go/tlb"
	"github.com/xssnick/tonutils-go/tvm/cell"
)

func encodeSignatureForTest(t *testing.T, key ed25519.PrivateKey, body *cell.Cell) (*cell.Cell, []byte) {
	t.Helper()
	signature := ed25519.Sign(key, body.Hash())
	return cell.BeginCell().MustStoreSlice(signature, 512).MustStoreRef(body).EndCell(), signature
}

func TestWalletEngineTransferRoundTrip(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	_, sender, err := WalletEngineAccount(pub, false)
	if err != nil {
		t.Fatalf("WalletEngineAccount: %v", err)
	}
	hash := make([]byte, 32)
	for i := range hash {
		hash[i] = byte(0x40 + i)
	}
	dest := address.NewAddress(0, 0, hash)

	body, err := BuildWalletEngineTransferBody(dest, 1_500_000_000, "hello world", 3, 1_800_000_000, 3, true, false)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	signed, _ := encodeSignatureForTest(t, priv, body)
	ext := &tlb.ExternalMessage{DstAddr: sender, Body: signed}

	got, err := ParseWalletEngineExternal(ext)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if got.WalletID != WalletEngineWalletID(false) || got.Seqno != 3 || got.SendMode != 3 || got.Expiry != 1_800_000_000 {
		t.Fatalf("unexpected header %+v", got)
	}
	if got.AmountNanoton != 1_500_000_000 || got.Comment != "hello world" || !got.Bounce {
		t.Fatalf("unexpected payload %+v", got)
	}
	if got.Dest == nil || got.Dest.String() != dest.String() {
		t.Fatalf("dest = %v, want %s", got.Dest, dest)
	}
	if !ed25519.Verify(pub, body.Hash(), got.Signature) {
		t.Fatal("signature does not verify")
	}
}

func TestWalletEngineTransferWithoutComment(t *testing.T) {
	dest := address.NewAddress(0, 0, make([]byte, 32))
	body, err := BuildWalletEngineTransferBody(dest, 1, "", 0, 1, 3, false, true)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	got, err := ParseWalletEngineBody(body)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if got.Comment != "" || got.Bounce {
		t.Fatalf("unexpected %+v", got)
	}
	if got.WalletID != WalletEngineWalletID(true) {
		t.Fatalf("wallet id = %x", got.WalletID)
	}
}

func TestWalletEngineParseRejectsForeignBody(t *testing.T) {
	foreign := cell.BeginCell().MustStoreUInt(0xdeadbeef, 32).EndCell()
	if _, err := ParseWalletEngineBody(foreign); err == nil {
		t.Fatal("foreign opcode accepted")
	}
	if _, err := ParseWalletEngineExternal(&tlb.ExternalMessage{Body: foreign}); err == nil {
		t.Fatal("foreign external accepted")
	}
	if _, err := ParseWalletEngineExternal(nil); err == nil {
		t.Fatal("nil external accepted")
	}
}
