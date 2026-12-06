// SPDX-License-Identifier: Apache-2.0
// gramsrv name-auction ABI v2 messages (docs/ton-abi-v2.md).

struct (0x47570101) AuctionOpen {
    queryId: uint64
    nameHash: uint256
    minBid: coins
    endsAt: uint32
    owner: address
}

struct (0x47570102) AuctionBid {
    queryId: uint64
    nameHash: uint256
    amount: coins
}

struct (0x47570103) AuctionSettle {
    queryId: uint64
    nameHash: uint256
}

struct (0xd53276db) Excesses {
    queryId: uint64
}
