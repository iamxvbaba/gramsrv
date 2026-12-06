// SPDX-License-Identifier: Apache-2.0
// gramsrv collectible-gift collection, mint ABI v2 (docs/ton-abi-v2.md).
//
// The collection accepts a signed Mint message from the mint authority. The
// authorization is bound to this collection address and carries an item index,
// owner and content; the collection deploys the item and initializes it.
//
// Builds with Acton 1.2.1; see ../README.md.
import "errors"
import "messages"
import "storage"

contract MintCollection {
    author: "gramsrv"
    version: "2.0.0"
    description: "gramsrv collectible-gift collection (mint ABI v2)"
    storage: MintCollectionStorage
}

const OP_MINT = 0x47580101

fun onInternalMessage(in: InMessage) {
    if (in.body.remainingBitsCount() < 32) {
        return; // top-up
    }
    // Unknown opcodes are accepted as top-ups (never throw on a stray deposit).
    if (in.body.preloadUint(32) != OP_MINT) {
        return;
    }

    var body = in.body;
    body.loadUint(32);
    val authorizationCell = body.loadRef();
    val signature = body.loadBits(512);

    var storage = lazy MintCollectionStorage.load();
    assert (
        isSignatureValid(authorizationCell.hash(), signature, storage.publicKey)
    ) throw ERROR_BAD_SIGNATURE;

    val auth = MintAuthorization.fromSlice(authorizationCell.beginParse());

    val now = blockchain.now();
    assert (auth.scheme == MINT_SCHEME_V2) throw ERROR_BAD_SCHEME;
    assert (auth.collection == contract.getAddress()) throw ERROR_WRONG_COLLECTION;
    assert (auth.subwalletId == storage.subwalletId) throw ERROR_BAD_SUBWALLET;
    assert (now >= auth.validSince && now <= auth.validUntil) throw ERROR_EXPIRED;

    // The index is the gift id and is not necessarily sequential, so it is not
    // required to equal nextItemIndex. Item addresses are index-derived, so a
    // replayed mint targets an already-initialized item and bounces.
    if (auth.itemIndex >= storage.nextItemIndex) {
        storage.nextItemIndex = auth.itemIndex + 1;
    }
    storage.save();

    // Deploying to the auto-deploy address attaches the item's StateInit; the
    // ItemInit body initializes owner and content.
    val deploy = createMessage({
        bounce: true,
        dest: calcDeployedItem(auth.itemIndex, storage.itemCode),
        value: 0,
        body: ItemInit { owner: auth.owner, content: auth.content },
    });
    deploy.send(SEND_MODE_CARRY_ALL_REMAINING_MESSAGE_VALUE);
}

get fun get_collection_data(): MintCollectionStorage {
    return MintCollectionStorage.load();
}

get fun get_nft_address_by_index(index: uint256): address {
    val storage = MintCollectionStorage.load();
    return calcDeployedItem(index, storage.itemCode).calculateAddress();
}

get fun get_mint_public_key(): uint256 {
    return MintCollectionStorage.load().publicKey;
}
