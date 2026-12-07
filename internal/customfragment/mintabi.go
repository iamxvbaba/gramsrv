package customfragment

import (
	"math/big"

	"github.com/xssnick/tonutils-go/address"
	"github.com/xssnick/tonutils-go/tvm/cell"

	"telesrv/internal/ton"
)

// Mint ABI opcodes. v1 is frozen: already-deployed collections speak it. v2 is
// gramsrv's own scheme (docs/ton-abi-v2.md). The two are distinct message sets
// bound to distinct collection addresses.
const (
	mintOpcodeV1 uint64 = 0x4637289b
	mintOpcodeV2 uint64 = 0x47580101
)

// mintSchemeV2 is the scheme tag stored in a v2 authorization, so a signature
// cannot be replayed against a v1 collection or another scheme.
const mintSchemeV2 uint64 = 2

// buildMintAuthorization returns the signed authorization cell and the mint
// opcode for the given ABI version.
//
// v1 is `subwalletId:32 | validSince:32 | validUntil:32 | itemIndex:256 |
// owner:address | ref(content)`.
//
// v2 adds a scheme tag and the collection address, so the signature is bound to
// the exact collection (and therefore the deployment) it was issued for.
func buildMintAuthorization(abi ton.ABIVersion, collection *address.Address, subwalletID uint32, validSince, validUntil int64, itemIndex *big.Int, owner *address.Address, content *cell.Cell) (*cell.Cell, uint64) {
	if abi == ton.ABIV2 {
		authorization := cell.BeginCell().
			MustStoreUInt(mintSchemeV2, 8).
			MustStoreUInt(uint64(subwalletID), 32).
			MustStoreUInt(uint64(validSince), 32).
			MustStoreUInt(uint64(validUntil), 32).
			MustStoreAddr(collection).
			MustStoreBigUInt(itemIndex, 256).
			MustStoreAddr(owner).
			MustStoreRef(content).
			EndCell()
		return authorization, mintOpcodeV2
	}
	authorization := cell.BeginCell().
		MustStoreUInt(uint64(subwalletID), 32).
		MustStoreUInt(uint64(validSince), 32).
		MustStoreUInt(uint64(validUntil), 32).
		MustStoreBigUInt(itemIndex, 256).
		MustStoreAddr(owner).
		MustStoreRef(content).
		EndCell()
	return authorization, mintOpcodeV1
}

// buildMintBody assembles the v1 mint body `op:32 | signature:512 |
// ref(authorization)`.
func buildMintBody(opcode uint64, signature []byte, authorization *cell.Cell) *cell.Cell {
	return cell.BeginCell().
		MustStoreUInt(opcode, 32).
		MustStoreSlice(signature, 512).
		MustStoreRef(authorization).
		EndCell()
}

// buildMintBodyV2 assembles the v2 mint body `op:32 | ref(authorization) |
// signature:512`. The signature is last so the collection can verify it in one
// slice, matching the common TON signed-message shape.
func buildMintBodyV2(opcode uint64, signature []byte, authorization *cell.Cell) *cell.Cell {
	return cell.BeginCell().
		MustStoreUInt(opcode, 32).
		MustStoreRef(authorization).
		MustStoreSlice(signature, 512).
		EndCell()
}
