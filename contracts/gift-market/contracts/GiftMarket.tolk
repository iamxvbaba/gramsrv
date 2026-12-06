// SPDX-License-Identifier: Apache-2.0
// gramsrv collectible-gift marketplace escrow, ABI v2 (docs/ton-abi-v2.md).
//
// One configured contract holds listings (escrowed NFTs, keyed by the item
// address) and offers (escrowed TON, keyed by the caller's random id). The
// contract is gramsrv's own work; see docs/ton-contracts-provenance.md.
import "errors"
import "messages"
import "storage"

contract GiftMarket {
    author: "gramsrv"
    version: "2.0.0"
    description: "gramsrv collectible-gift marketplace escrow (ABI v2)"
    incomingMessages: AllowedMessage
    storage: GiftMarketStorage
}

type AllowedMessage =
    | OwnershipAssigned
    | SaleChangePrice
    | SaleCancel
    | SaleBuy
    | OfferCreate
    | OfferDecline
    | OfferCancel
    | OfferExpire

const NFT_TRANSFER_VALUE = grams("0.0028")

fun onInternalMessage(in: InMessage) {
    // A top-up with no body is always accepted.
    if (in.body.isEmpty()) {
        return;
    }

    // Escrow is created by transferring an item here with a forward payload, so
    // the first thing to handle is the TEP-62 ownership notification. Its
    // forward payload is either SaleCreate or OfferAccept.
    if (in.body.preloadUint(32) == OP_OWNERSHIP_ASSIGNED) {
        handleOwnershipAssigned(in.senderAddress, in.body);
        return;
    }

    val msg = lazy AllowedMessage.fromSlice(in.body);

    match (msg) {
        OwnershipAssigned => throw ERROR_UNKNOWN_OP,
        SaleChangePrice => applySaleChangePrice(in.senderAddress, msg),
        SaleCancel => applySaleCancel(in.senderAddress, msg),
        SaleBuy => applySaleBuy(in.senderAddress, in.valueCoins, msg),
        OfferCreate => applyOfferCreate(in.senderAddress, in.valueCoins, msg),
        OfferDecline => applyOfferDecline(in.senderAddress, msg),
        OfferCancel => applyOfferCancel(in.senderAddress, msg),
        OfferExpire => applyOfferExpire(msg),
        else => throw ERROR_UNKNOWN_OP,
    }
}

fun handleOwnershipAssigned(sender: address, body: slice) {
    val notification = OwnershipAssigned.fromSlice(body);
    val item = sender;
    val forward = unpackForwardPayload(notification.forwardPayload);
    val forwardOp = forward.preloadUint(32);

    if (forwardOp == OP_SALE_CREATE) {
        val create = SaleCreate.fromSlice(forward);
        val royalty = create.royalty.load();
        assert (create.item == item) throw ERROR_WRONG_ITEM;
        assert (notification.previousOwner == create.seller) throw ERROR_NOT_OWNER;

        var storage = lazy GiftMarketStorage.load();
        var sales = storage.sales.load();
        sales.set(item, SaleState {
            seller: create.seller,
            price: create.price,
            royaltyBps: royalty.bps,
            royaltyRecipient: royalty.recipient,
            offerMin: create.offerMin,
            expiresAt: create.expiresAt,
            mode: create.mode,
            phase: SALE_ACTIVE,
        });
        storage.sales = sales.toCell();
        storage.save();
        return;
    }

    if (forwardOp == OP_OFFER_ACCEPT) {
        val accept = OfferAccept.fromSlice(forward);
        assert (accept.item == item) throw ERROR_WRONG_ITEM;
        assert (notification.previousOwner == accept.seller) throw ERROR_NOT_OWNER;

        var storage = lazy GiftMarketStorage.load();
        var offers = storage.offers.load();
        val found = offers.get(accept.offerId);
        assert (found.isFound) throw ERROR_OFFER_NOT_PENDING;
        var offer = found.loadValue();
        assert (offer.phase == OFFER_PENDING) throw ERROR_OFFER_NOT_PENDING;
        assert (offer.item == item) throw ERROR_WRONG_ITEM;
        // An expired offer must be refunded, not accepted: an owner accepting
        // while anyone races OfferExpire would otherwise be non-deterministic.
        assert (blockchain.now() < offer.expiresAt) throw ERROR_OFFER_EXPIRED;

        // Pay the seller the full escrowed amount, then release the item to the
        // buyer's recipient.
        pay(accept.seller, offer.amount, accept.queryId);

        offer.phase = OFFER_ACCEPTED;
        offers.set(accept.offerId, offer);
        storage.offers = offers.toCell();
        storage.save();

        releaseItem(item, offer.recipient, sender, accept.queryId);
        return;
    }

    throw ERROR_UNKNOWN_OP;
}

fun applySaleChangePrice(sender: address, msg: SaleChangePrice) {
    assert (msg.price > 0) throw ERROR_BAD_PRICE;
    var storage = lazy GiftMarketStorage.load();
    var sales = storage.sales.load();
    val found = sales.get(msg.item);
    assert (found.isFound) throw ERROR_SALE_NOT_ACTIVE;
    var sale = found.loadValue();
    assert (sale.phase == SALE_ACTIVE) throw ERROR_SALE_NOT_ACTIVE;
    assert (sender == sale.seller) throw ERROR_NOT_OWNER;
    sale.price = msg.price;
    sales.set(msg.item, sale);
    storage.sales = sales.toCell();
    storage.save();
}

fun applySaleCancel(sender: address, msg: SaleCancel) {
    var storage = lazy GiftMarketStorage.load();
    var sales = storage.sales.load();
    val found = sales.get(msg.item);
    assert (found.isFound) throw ERROR_SALE_NOT_ACTIVE;
    var sale = found.loadValue();
    assert (sale.phase == SALE_ACTIVE) throw ERROR_SALE_NOT_ACTIVE;
    assert (sender == sale.seller) throw ERROR_NOT_OWNER;

    sale.phase = SALE_CANCELLED;
    sales.set(msg.item, sale);
    storage.sales = sales.toCell();
    storage.save();

    releaseItem(msg.item, sale.seller, msg.feeRecipient, msg.queryId);
}

fun applySaleBuy(sender: address, valueCoins: coins, msg: SaleBuy) {
    var storage = lazy GiftMarketStorage.load();
    var sales = storage.sales.load();
    val found = sales.get(msg.item);
    assert (found.isFound) throw ERROR_SALE_NOT_ACTIVE;
    var sale = found.loadValue();
    assert (sale.phase == SALE_ACTIVE) throw ERROR_SALE_NOT_ACTIVE;
    // The mode bit gates immediate purchase: a listing with mode fixed (bit 0)
    // can be bought outright; an offers-only listing cannot.
    if ((sale.mode & SALE_CREATE_MODE_FIXED) == 0) {
        throw ERROR_SALE_NOT_ACTIVE;
    }

    val total = sale.price + sale.price * sale.royaltyBps / 10000;
    assert (msg.expectedPrice >= sale.price) throw ERROR_BAD_PRICE;
    assert (valueCoins >= total) throw ERROR_INSUFFICIENT_VALUE;

    pay(sale.seller, sale.price, msg.queryId);
    if (sale.royaltyBps > 0) {
        pay(sale.royaltyRecipient, sale.price * sale.royaltyBps / 10000, msg.queryId);
    }
    // Return any overpayment so nothing is stranded in the contract.
    if (valueCoins > total) {
        pay(sender, valueCoins - total, msg.queryId);
    }

    sale.phase = SALE_SOLD;
    sales.set(msg.item, sale);
    storage.sales = sales.toCell();
    storage.save();

    releaseItem(msg.item, msg.recipient, sender, msg.queryId);
}

fun applyOfferCreate(sender: address, valueCoins: coins, msg: OfferCreate) {
    assert (msg.amount > 0) throw ERROR_BAD_PRICE;
    assert (msg.offerId != 0) throw ERROR_BAD_CONFIG;
    // A zero expiry would be immediately expired (and could never be accepted),
    // so require a real deadline, matching the Go builder.
    assert (msg.expiresAt != 0) throw ERROR_BAD_CONFIG;
    // The offer must actually be funded: the marketplace pays it out of its
    // own balance on acceptance, so an unfunded offer would drain other users'
    // escrow.
    assert (valueCoins >= msg.amount) throw ERROR_INSUFFICIENT_VALUE;

    var storage = lazy GiftMarketStorage.load();
    var offers = storage.offers.load();
    assert (!offers.exists(msg.offerId)) throw ERROR_OFFER_ALREADY_EXISTS;

    // Against a live listing: the owner cannot offer on its own item, and the
    // listing's offer floor is enforced.
    val sales = storage.sales.load();
    val saleLookup = sales.get(msg.item);
    if (saleLookup.isFound) {
        val sale = saleLookup.loadValue();
        if (sale.seller == sender) {
            throw ERROR_NOT_OWNER;
        }
        if (sale.offerMin > 0 && msg.amount < sale.offerMin) {
            throw ERROR_OFFER_BELOW_MIN;
        }
    }

    offers.set(msg.offerId, OfferState {
        item: msg.item,
        buyer: sender,
        recipient: msg.recipient,
        amount: msg.amount,
        expiresAt: msg.expiresAt,
        fineBps: msg.fineBps,
        phase: OFFER_PENDING,
    });
    storage.offers = offers.toCell();
    storage.save();

    // Return any attached excess, so exactly `amount` is escrowed per offer.
    if (valueCoins > msg.amount) {
        pay(sender, valueCoins - msg.amount, msg.queryId);
    }
}

fun applyOfferDecline(sender: address, msg: OfferDecline) {
    var storage = lazy GiftMarketStorage.load();
    val sales = storage.sales.load();
    val saleLookup = sales.get(msg.item);
    assert (saleLookup.isFound) throw ERROR_SALE_NOT_ACTIVE;
    val seller = saleLookup.loadValue().seller;

    var offers = storage.offers.load();
    val found = offers.get(msg.offerId);
    assert (found.isFound) throw ERROR_OFFER_NOT_PENDING;
    var offer = found.loadValue();
    assert (offer.item == msg.item) throw ERROR_WRONG_ITEM;
    assert (offer.phase == OFFER_PENDING) throw ERROR_OFFER_NOT_PENDING;
    assert (sender == seller) throw ERROR_NOT_OWNER;

    // A decline is terminal and refunds the buyer in full, so a declined
    // offer's funds cannot linger in the shared escrow.
    pay(offer.buyer, offer.amount, msg.queryId);

    offer.phase = OFFER_DECLINED;
    offers.set(msg.offerId, offer);
    storage.offers = offers.toCell();
    storage.save();
}

fun applyOfferCancel(sender: address, msg: OfferCancel) {
    var storage = lazy GiftMarketStorage.load();
    var offers = storage.offers.load();
    val found = offers.get(msg.offerId);
    assert (found.isFound) throw ERROR_OFFER_NOT_PENDING;
    var offer = found.loadValue();
    assert (offer.item == msg.item) throw ERROR_WRONG_ITEM;
    assert (offer.phase == OFFER_PENDING) throw ERROR_OFFER_NOT_PENDING;
    assert (sender == offer.buyer) throw ERROR_NOT_OWNER;

    // Before expiry a fine goes to the marketplace owner (`floor(amount *
    // fineBps / 10000)`, capped at the amount) so the penalty cannot be
    // directed by, or back to, the canceller; at or after expiry the buyer is
    // refunded in full. The offered TON is escrowed at this contract.
    var refund = offer.amount;
    if (blockchain.now() < offer.expiresAt) {
        var fine = offer.amount * offer.fineBps / 10000;
        if (fine > offer.amount) {
            fine = offer.amount;
        }
        if (fine > 0) {
            pay(storage.owner, fine, msg.queryId);
            refund -= fine;
        }
    }
    if (refund > 0) {
        pay(offer.buyer, refund, msg.queryId);
    }

    offer.phase = OFFER_CANCELLED;
    offers.set(msg.offerId, offer);
    storage.offers = offers.toCell();
    storage.save();
}

// OfferExpire is permissionless: anyone may refund an expired offer so escrowed
// funds cannot get stuck.
fun applyOfferExpire(msg: OfferExpire) {
    var storage = lazy GiftMarketStorage.load();
    var offers = storage.offers.load();
    val found = offers.get(msg.offerId);
    assert (found.isFound) throw ERROR_OFFER_NOT_PENDING;
    var offer = found.loadValue();
    assert (offer.phase == OFFER_PENDING) throw ERROR_OFFER_NOT_PENDING;
    assert (blockchain.now() >= offer.expiresAt) throw ERROR_OFFER_NOT_EXPIRED;

    pay(offer.buyer, offer.amount, msg.queryId);

    offer.phase = OFFER_EXPIRED;
    offers.set(msg.offerId, offer);
    storage.offers = offers.toCell();
    storage.save();
}

// pay sends `amount` to `dest`, paying the fee separately so the recipient
// receives the full amount.
fun pay(dest: address, amount: coins, queryId: uint64) {
    if (amount <= 0) {
        return;
    }
    val payMessage = createMessage({
        bounce: false,
        dest,
        value: amount,
        body: Excesses { queryId },
    });
    payMessage.send(SEND_MODE_PAY_FEES_SEPARATELY);
}

// releaseItem sends a TEP-62 transfer of the escrowed item to `newOwner`.
fun releaseItem(item: address, newOwner: address, responseDestination: address, queryId: uint64) {
    val transferMessage = createMessage({
        bounce: true,
        dest: item,
        value: NFT_TRANSFER_VALUE,
        body: NftTransfer {
            queryId,
            newOwner,
            responseDestination,
            customPayload: null,
            forwardAmount: 0,
            forwardPayload: emptyForwardPayload(),
        },
    });
    transferMessage.send(SEND_MODE_PAY_FEES_SEPARATELY);
}

get fun saleData(item: address): SaleState? {
    val storage = GiftMarketStorage.load();
    val sales = storage.sales.load();
    val found = sales.get(item);
    if (!found.isFound) {
        return null;
    }
    return found.loadValue();
}

get fun offerData(offerId: uint64): OfferState? {
    val storage = GiftMarketStorage.load();
    val offers = storage.offers.load();
    val found = offers.get(offerId);
    if (!found.isFound) {
        return null;
    }
    return found.loadValue();
}

get fun owner(): address {
    return GiftMarketStorage.load().owner;
}
