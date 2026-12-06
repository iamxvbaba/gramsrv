import "@acton/build"
import "@acton/emulation/network"
import "@acton/emulation/testing"
import "@acton/testing/expect"

import "../contracts/messages"
import "../contracts/storage"
import "../wrappers/MintCollection.gen"
import "../wrappers/MintItem.gen"

const MINT_OP = 0x47580101
const MINT_SCHEME = 2
const SUBWALLET_ID = 7

fun mintBody(collection: address, index: uint256, owner: address, content: cell, now: uint32): cell {
    val authorization = MintAuthorization {
        scheme: MINT_SCHEME,
        subwalletId: SUBWALLET_ID,
        validSince: now,
        validUntil: now + 600,
        collection,
        itemIndex: index,
        owner,
        content,
    }.toCell();
    // A well-formed 512-bit signature. The emulator accepts it because the test
    // enables checksig-ignore; the contract's signature check is exercised for
    // shape, not cryptographic validity.
    val signature = beginCell().storeUint(0, 256).storeUint(0, 256).endCell().beginParse();
    return beginCell()
        .storeUint(MINT_OP, 32)
        .storeRef(authorization)
        .storeSlice(signature)
        .endCell();
}

get fun `test mint deploys an item to its index address`() {
    testing.setChecksigIgnore(true);

    val collectionOwner = testing.treasury("collection-owner");
    val minter = testing.treasury("minter");
    val recipient = testing.treasury("recipient");

    val collection = MintCollection.fromStorage(MintCollectionStorage {
        owner: collectionOwner.address,
        subwalletId: SUBWALLET_ID,
        publicKey: 0,
        itemCode: build("MintItem"),
        content: beginCell().endCell(),
        nextItemIndex: 0,
    });
    val deploy = collection.deploy(collectionOwner.address, { value: grams("1") });
    expect(deploy).toHaveSuccessfulDeploy({ to: collection.address });

    val now = testing.getNow();
    val content = beginCell().storeUint(1, 8).endCell();
    val body = mintBody(collection.address, 1, recipient.address, content, now);
    val mint = collection.sendAny(minter.address, body, { value: grams("1") });
    expect(mint).toHaveSuccessfulTx({ from: minter.address, to: collection.address });

    // The item address is derivable from the index alone (the withdrawal
    // verifier relies on this) and the item is deployed and initialized.
    val itemAddress = collection.getNftAddressByIndex(1);
    expect(testing.isDeployed(itemAddress)).toBeTrue();

    val data = MintItem.fromAddress(itemAddress).getNftData();
    expect(data.initialized).toBeTrue();
    expect(data.collectionAddress).toEqual(collection.address);
    expect(data.ownerAddress!).toEqual(recipient.address);
}

get fun `test mint rejects an authorization for another collection`() {
    testing.setChecksigIgnore(true);

    val collectionOwner = testing.treasury("collection-owner");
    val otherCollection = testing.treasury("other-collection");
    val recipient = testing.treasury("recipient");

    val collection = MintCollection.fromStorage(MintCollectionStorage {
        owner: collectionOwner.address,
        subwalletId: SUBWALLET_ID,
        publicKey: 0,
        itemCode: build("MintItem"),
        content: beginCell().endCell(),
        nextItemIndex: 0,
    });
    collection.deploy(collectionOwner.address, { value: grams("1") });

    val now = testing.getNow();
    val body = mintBody(otherCollection.address, 1, recipient.address, beginCell().endCell(), now);
    val mint = collection.sendAny(collectionOwner.address, body, { value: grams("1") });
    expect(mint).toHaveFailedTx({
        from: collectionOwner.address,
        to: collection.address,
        exitCode: 412, // ERROR_WRONG_COLLECTION
    });
}
