// SPDX-License-Identifier: Apache-2.0
// gramsrv collectible-gift item, mint ABI v2 (docs/ton-abi-v2.md).
//
// Deployed by the collection; starts uninitialized and accepts an ItemInit from
// its collection, then behaves as a standard TEP-62 item.
//
// Builds with Acton 1.2.1; see ../README.md.
import "errors"
import "messages"
import "storage"

contract MintItem {
    author: "gramsrv"
    version: "2.0.0"
    description: "gramsrv collectible-gift item (mint ABI v2)"
    storage: MintItemInitialized
    storageAtDeployment: MintItemNotInitialized
}

const OP_TRANSFER = 0x5fcc3d14
const OP_GET_STATIC_DATA = 0x2fcb26a2

fun onInternalMessage(in: InMessage) {
    val loading = startLoadingMintItemStorage();

    if (!loading.isInitialized()) {
        val uninit = loading.parseNotInitialized();
        assert (in.senderAddress == uninit.collectionAddress) throw ERROR_NOT_COLLECTION;

        val init = ItemInit.fromSlice(in.body);
        MintItemInitialized {
            index: uninit.index,
            collectionAddress: uninit.collectionAddress,
            ownerAddress: init.owner,
            content: init.content,
        }.save();
        return;
    }

    var storage = loading.parseInitialized();
    if (in.body.isEmpty()) {
        return; // top-up
    }

    val op = in.body.preloadUint(32);

    if (op == OP_TRANSFER) {
        val transfer = NftTransfer.fromSlice(in.body);
        assert (in.senderAddress == storage.ownerAddress) throw ERROR_NOT_OWNER;

        val newOwner = transfer.newOwner;
        storage.ownerAddress = newOwner;
        storage.save();

        // Notify the new owner (TEP-62 OwnershipAssigned) carrying the forward
        // payload the transfer specified.
        val notify = createMessage({
            bounce: false,
            dest: newOwner,
            value: transfer.forwardAmount,
            body: OwnershipAssigned {
                queryId: transfer.queryId,
                previousOwner: in.senderAddress,
                forwardPayload: transfer.forwardPayload,
            },
        });
        notify.send(SEND_MODE_PAY_FEES_SEPARATELY);
        return;
    }

    if (op == OP_GET_STATIC_DATA) {
        val req = GetStaticData.fromSlice(in.body);
        val reply = createMessage({
            bounce: false,
            dest: in.senderAddress,
            value: 0,
            body: ReportStaticData {
                queryId: req.queryId,
                index: storage.index,
                collectionAddress: storage.collectionAddress,
            },
        });
        reply.send(SEND_MODE_CARRY_ALL_REMAINING_MESSAGE_VALUE);
        return;
    }

    throw ERROR_UNKNOWN_OP;
}

get fun get_nft_data(): MintItemDataReply {
    val loading = startLoadingMintItemStorage();

    if (!loading.isInitialized()) {
        val uninit = loading.parseNotInitialized();
        return {
            initialized: false,
            index: uninit.index,
            collectionAddress: uninit.collectionAddress,
            ownerAddress: null,
            content: null,
        };
    }

    val st = loading.parseInitialized();
    return {
        initialized: true,
        index: st.index,
        collectionAddress: st.collectionAddress,
        ownerAddress: st.ownerAddress,
        content: st.content,
    };
}
