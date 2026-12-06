// SPDX-License-Identifier: Apache-2.0
// gramsrv mint ABI v2 storage (docs/ton-abi-v2.md).

// The scheme tag stored in a v2 authorization.
const MINT_SCHEME_V2: uint8 = 2

struct MintCollectionStorage {
    owner: address
    subwalletId: uint32
    publicKey: uint256
    itemCode: cell
    content: cell
    nextItemIndex: uint256
}

fun MintCollectionStorage.load(): MintCollectionStorage {
    return MintCollectionStorage.fromCell(contract.getData());
}

fun MintCollectionStorage.save(self) {
    contract.setData(self.toCell());
}

// An item's address must be derivable from its index alone (the withdrawal
// verifier reads it that way), so the address-bearing data is only
// { index, collection }. Owner and content are delivered after deployment.
struct MintItemNotInitialized {
    index: uint256
    collectionAddress: address
}

struct MintItemInitialized {
    index: uint256
    collectionAddress: address
    ownerAddress: address
    content: cell
}

fun calcDeployedItem(index: uint256, itemCode: cell): AutoDeployAddress {
    val data = MintItemNotInitialized {
        index,
        collectionAddress: contract.getAddress(),
    };
    return { workchain: BASECHAIN, stateInit: { code: itemCode, data: data.toCell() } };
}

struct MintItemMaybeNotInitialized {
    contractData: slice
}

fun startLoadingMintItemStorage(): MintItemMaybeNotInitialized {
    return { contractData: contract.getData().beginParse() };
}

fun MintItemMaybeNotInitialized.isInitialized(self): bool {
    return self.contractData.remainingRefsCount() > 0;
}

fun MintItemMaybeNotInitialized.parseNotInitialized(self): MintItemNotInitialized {
    return MintItemNotInitialized.fromSlice(self.contractData);
}

fun MintItemMaybeNotInitialized.parseInitialized(self): MintItemInitialized {
    return MintItemInitialized.fromSlice(self.contractData);
}

fun MintItemInitialized.save(self) {
    contract.setData(self.toCell());
}

struct MintItemDataReply {
    initialized: bool
    index: uint256
    collectionAddress: address
    ownerAddress: address?
    content: cell?
}
