package customfragment

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"math/big"
	"testing"
	"time"

	"github.com/xssnick/tonutils-go/tvm/cell"

	"telesrv/internal/ton"
)

// The v2 mint authorization adds a scheme tag and the collection address, so a
// signature is bound to the exact collection it was issued for.
func TestIntentV2BindsCollectionAndScheme(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	service, _, _, owner := testService(t, now)
	service.abi = ton.ABIV2

	intent, err := service.Intent(context.Background(), "withdraw-token", owner.String(), now)
	if err != nil {
		t.Fatal(err)
	}
	boc, err := base64.StdEncoding.DecodeString(intent.Payload)
	if err != nil {
		t.Fatal(err)
	}
	body, err := cell.FromBOC(boc)
	if err != nil {
		t.Fatal(err)
	}
	slice, err := body.BeginParse()
	if err != nil {
		t.Fatal(err)
	}
	opcode, err := slice.LoadUInt(32)
	if err != nil || opcode != mintOpcodeV2 {
		t.Fatalf("opcode=%x err=%v want v2 %x", opcode, err, mintOpcodeV2)
	}
	authorization, err := slice.LoadRefCell()
	if err != nil {
		t.Fatal(err)
	}
	signature, err := slice.LoadSlice(512)
	if err != nil {
		t.Fatal(err)
	}
	if !ed25519.Verify(service.publicKey, authorization.Hash(), signature) {
		t.Fatal("signature does not cover the v2 authorization cell")
	}

	auth, err := authorization.BeginParse()
	if err != nil {
		t.Fatal(err)
	}
	scheme, _ := auth.LoadUInt(8)
	subwallet, _ := auth.LoadUInt(32)
	_, _ = auth.LoadUInt(32) // validSince
	_, _ = auth.LoadUInt(32) // validUntil
	collection, err := auth.LoadAddr()
	if err != nil {
		t.Fatal(err)
	}
	index, _ := auth.LoadBigUInt(256)
	parsedOwner, err := auth.LoadAddr()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := auth.LoadRefCell(); err != nil {
		t.Fatal(err)
	}
	if scheme != mintSchemeV2 || subwallet != uint64(defaultSubwalletID) ||
		!collection.Equals(service.collection) || index.Cmp(big.NewInt(42)) != 0 ||
		!parsedOwner.Equals(owner) {
		t.Fatalf("v2 authorization mismatch: scheme=%d subwallet=%x collection=%s index=%s owner=%s",
			scheme, subwallet, collection.StringRaw(), index, parsedOwner.StringRaw())
	}
}

// The v1 and v2 bodies must differ (scheme + collection + opcode), so a v1
// collection is never handed a v2 body and vice versa.
func TestMintV1AndV2BodiesDiffer(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	service, _, _, owner := testService(t, now)

	v1, err := service.Intent(context.Background(), "withdraw-token", owner.String(), now)
	if err != nil {
		t.Fatal(err)
	}
	service.abi = ton.ABIV2
	v2, err := service.Intent(context.Background(), "withdraw-token", owner.String(), now)
	if err != nil {
		t.Fatal(err)
	}
	if v1.Payload == v2.Payload {
		t.Fatal("v1 and v2 payloads are identical")
	}
}
