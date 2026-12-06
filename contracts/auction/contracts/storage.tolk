// SPDX-License-Identifier: Apache-2.0
// gramsrv name-auction ABI v2 storage (docs/ton-abi-v2.md).

struct AuctionState {
    owner: address
    minBid: coins
    highestBid: coins
    highestBidder: address?
    endsAt: uint32
    settled: bool
}

type AuctionsMap = map<uint256, AuctionState>

struct AuctionStorage {
    owner: address
    auctions: Cell<AuctionsMap>
}

fun AuctionStorage.load(): AuctionStorage {
    return AuctionStorage.fromCell(contract.getData());
}

fun AuctionStorage.save(self) {
    contract.setData(self.toCell());
}

fun AuctionStorage.empty(owner: address): AuctionStorage {
    val auctions: AuctionsMap = [];
    return { owner, auctions: auctions.toCell() };
}
