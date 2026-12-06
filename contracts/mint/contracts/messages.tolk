// SPDX-License-Identifier: Apache-2.0
// gramsrv mint ABI v2 messages (docs/ton-abi-v2.md).

// The signed mint authorization, referenced by a Mint body. The server signs the
// authorization cell hash with the mint-authority key.
struct MintAuthorization {
    scheme: uint8
    subwalletId: uint32
    validSince: uint32
    validUntil: uint32
    collection: address
    itemIndex: uint256
    owner: address
    content: cell
}

// Mint#47580101: op:32 | ref(authorization) | signature:512.
struct (0x47580101) Mint {
    authorization: Cell<MintAuthorization>
    signature: RemainingBitsAndRefs
}

// Sent by the collection to a freshly deployed item to initialize it.
struct ItemInit {
    owner: address
    content: cell
}

// TEP-62.
struct (0x5fcc3d14) NftTransfer {
    queryId: uint64
    newOwner: address
    responseDestination: address?
    customPayload: cell?
    forwardAmount: coins
    forwardPayload: RemainingBitsAndRefs
}

struct (0x05138d91) OwnershipAssigned {
    queryId: uint64
    previousOwner: address
    forwardPayload: RemainingBitsAndRefs
}

struct (0xd53276db) Excesses {
    queryId: uint64
}

struct (0x2fcb26a2) GetStaticData {
    queryId: uint64
}

struct (0x8b771735) ReportStaticData {
    queryId: uint64
    index: uint256
    collectionAddress: address
}

fun emptyForwardPayload(): RemainingBitsAndRefs {
    return beginCell().storeBool(false).toSlice();
}
