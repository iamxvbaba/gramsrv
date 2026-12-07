import "@acton/emulation/network"
import "@acton/emulation/testing"
import "@acton/testing/expect"

import "../contracts/messages"
import "../contracts/storage"
import "../wrappers/GiftMarket.gen"

fun deployMarket(owner: address): GiftMarket {
    val market = GiftMarket.fromStorage(GiftMarketStorage.empty(owner));
    val deploy = market.deploy(owner, { value: grams("1") });
    expect(deploy).toHaveSuccessfulDeploy({ to: market.address });
    return market;
}

// Escrows an item by sending an OwnershipAssigned whose forward payload is a
// SaleCreate body carried as a ref (TEP-62 Either ^Cell), the way a wallet
// delivers a body far larger than one cell.
fun escrowListing(
    market: GiftMarket,
    item: address,
    seller: address,
    price: coins,
    offerMin: coins,
): SendResultList {
    val create = SaleCreate {
        queryId: 1,
        item,
        seller,
        price,
        offerMin,
        expiresAt: 0,
        mode: SALE_CREATE_MODE_FIXED,
        royalty: SaleRoyalty { recipient: seller, bps: 0 }.toCell(),
    }.toCell();
    val forward = beginCell().storeBool(true).storeRef(create).toSlice();
    val notification = OwnershipAssigned {
        queryId: 1,
        previousOwner: seller,
        forwardPayload: forward,
    };
    return market.sendAny(item, notification.toCell(), { value: grams("0.1") });
}

// Accepts an offer by escrowing the item with an OfferAccept forward payload.
fun acceptOffer(market: GiftMarket, item: address, seller: address, offerId: uint64): SendResultList {
    val accept = OfferAccept { queryId: 1, item, seller, offerId }.toCell();
    val forward = beginCell().storeBool(true).storeRef(accept).toSlice();
    val notification = OwnershipAssigned {
        queryId: 1,
        previousOwner: seller,
        forwardPayload: forward,
    };
    return market.sendAny(item, notification.toCell(), { value: grams("0.1") });
}

get fun `test marketplace list, reprice and buy with change`() {
    val owner = testing.treasury("owner");
    val item = testing.treasury("item");
    val seller = testing.treasury("seller");
    val buyer = testing.treasury("buyer");
    val market = deployMarket(owner.address);

    val listing = escrowListing(market, item.address, seller.address, grams("10"), 0);
    expect(listing).toHaveSuccessfulTx({ from: item.address, to: market.address });

    val sale = market.saleData(item.address);
    expect(sale == null).toBeFalse();
    expect(sale!.seller).toEqual(seller.address);
    expect(sale!.price).toEqual(grams("10"));
    expect(sale!.phase).toEqual(SALE_ACTIVE);

    // A non-owner cannot reprice the listing.
    val bad = market.sendSaleChangePrice(buyer.address, 2, item.address, grams("20"));
    expect(bad).toHaveFailedTx({ from: buyer.address, to: market.address, exitCode: 401 });

    // The seller reprices, then a buyer buys with an overpayment; the excess is
    // returned, so the sale still completes.
    val reprice = market.sendSaleChangePrice(seller.address, 3, item.address, grams("15"));
    expect(reprice).toHaveSuccessfulTx({ from: seller.address, to: market.address });
    expect(market.saleData(item.address)!.price).toEqual(grams("15"));

    val buy = market.sendSaleBuy(buyer.address, 4, item.address, grams("15"), buyer.address, { value: grams("20") });
    expect(buy).toHaveSuccessfulTx({ from: buyer.address, to: market.address });
    expect(market.saleData(item.address)!.phase).toEqual(SALE_SOLD);
}

get fun `test marketplace offer must be funded`() {
    val owner = testing.treasury("owner");
    val item = testing.treasury("item");
    val seller = testing.treasury("seller");
    val buyer = testing.treasury("buyer");
    val market = deployMarket(owner.address);
    escrowListing(market, item.address, seller.address, grams("10"), 0);

    val now = testing.getNow();
    // Value attached is below the offered amount: refused, so it cannot be paid
    // out of other users' escrow on acceptance.
    val underfunded = market.sendOfferCreate(
        buyer.address,
        1,
        item.address,
        grams("5"),
        now + 3600,
        0,
        buyer.address,
        7,
        { value: grams("1") },
    );
    expect(underfunded).toHaveFailedTx({
        from: buyer.address,
        to: market.address,
        exitCode: 405, // ERROR_INSUFFICIENT_VALUE
    });
    expect(market.offerData(7) == null).toBeTrue();
}

get fun `test marketplace offer respects the listing offer floor`() {
    val owner = testing.treasury("owner");
    val item = testing.treasury("item");
    val seller = testing.treasury("seller");
    val buyer = testing.treasury("buyer");
    val market = deployMarket(owner.address);
    escrowListing(market, item.address, seller.address, grams("10"), grams("5"));

    val now = testing.getNow();
    val belowMin = market.sendOfferCreate(
        buyer.address,
        1,
        item.address,
        grams("3"),
        now + 3600,
        0,
        buyer.address,
        7,
        { value: grams("3") },
    );
    expect(belowMin).toHaveFailedTx({
        from: buyer.address,
        to: market.address,
        exitCode: 414, // ERROR_OFFER_BELOW_MIN
    });

    val enough = market.sendOfferCreate(
        buyer.address,
        2,
        item.address,
        grams("5"),
        now + 3600,
        0,
        buyer.address,
        8,
        { value: grams("5") },
    );
    expect(enough).toHaveSuccessfulTx({ from: buyer.address, to: market.address });
}

get fun `test marketplace offer decline refunds the buyer`() {
    val owner = testing.treasury("owner");
    val item = testing.treasury("item");
    val seller = testing.treasury("seller");
    val buyer = testing.treasury("buyer");
    val market = deployMarket(owner.address);
    escrowListing(market, item.address, seller.address, grams("10"), 0);

    val now = testing.getNow();
    val create = market.sendOfferCreate(
        buyer.address,
        1,
        item.address,
        grams("5"),
        now + 3600,
        0,
        buyer.address,
        7,
        { value: grams("5") },
    );
    expect(create).toHaveSuccessfulTx({ from: buyer.address, to: market.address });

    val escrowed = testing.getAccountBalance(market.address);
    val decline = market.sendOfferDecline(seller.address, 2, item.address, 7);
    expect(decline).toHaveSuccessfulTx({ from: seller.address, to: market.address });
    expect(market.offerData(7)!.phase).toEqual(OFFER_DECLINED);
    // The refund left the contract: a declined offer cannot lock funds.
    expect(testing.getAccountBalance(market.address)).toBeLess(escrowed);
}

get fun `test marketplace offer can be accepted, but not after expiry`() {
    val owner = testing.treasury("owner");
    val item = testing.treasury("item");
    val seller = testing.treasury("seller");
    val buyer = testing.treasury("buyer");
    val market = deployMarket(owner.address);
    escrowListing(market, item.address, seller.address, grams("10"), 0);

    val now = testing.getNow();
    market.sendOfferCreate(buyer.address, 1, item.address, grams("5"), now + 3600, 0, buyer.address, 7, { value: grams("5") });

    // After expiry an accept is refused; the offer is refunded instead.
    testing.setNow(now + 7200);
    val late = acceptOffer(market, item.address, seller.address, 7);
    expect(late).toHaveFailedTx({ from: item.address, to: market.address, exitCode: 415 });

    val expire = market.sendOfferExpire(seller.address, 2, item.address, 7);
    expect(expire).toHaveSuccessfulTx({ from: seller.address, to: market.address });
    expect(market.offerData(7)!.phase).toEqual(OFFER_EXPIRED);
}

get fun `test marketplace offer accepted before expiry`() {
    val owner = testing.treasury("owner");
    val item = testing.treasury("item");
    val seller = testing.treasury("seller");
    val buyer = testing.treasury("buyer");
    val market = deployMarket(owner.address);
    escrowListing(market, item.address, seller.address, grams("10"), 0);

    val now = testing.getNow();
    market.sendOfferCreate(buyer.address, 1, item.address, grams("5"), now + 3600, 0, buyer.address, 7, { value: grams("5") });

    val accept = acceptOffer(market, item.address, seller.address, 7);
    expect(accept).toHaveSuccessfulTx({ from: item.address, to: market.address });
    expect(market.offerData(7)!.phase).toEqual(OFFER_ACCEPTED);
}

get fun `test marketplace offer buyer cancel and expiry`() {
    val owner = testing.treasury("owner");
    val item = testing.treasury("item");
    val seller = testing.treasury("seller");
    val buyer = testing.treasury("buyer");
    val market = deployMarket(owner.address);
    escrowListing(market, item.address, seller.address, grams("10"), 0);

    val now = testing.getNow();
    market.sendOfferCreate(buyer.address, 1, item.address, grams("5"), now + 3600, 0, buyer.address, 7, { value: grams("5") });
    val cancel = market.sendOfferCancel(buyer.address, 2, item.address, 7);
    expect(cancel).toHaveSuccessfulTx({ from: buyer.address, to: market.address });
    expect(market.offerData(7)!.phase).toEqual(OFFER_CANCELLED);

    market.sendOfferCreate(buyer.address, 3, item.address, grams("10"), now + 3600, 500, buyer.address, 8, { value: grams("10") });
    val early = market.sendOfferExpire(seller.address, 4, item.address, 8);
    expect(early).toHaveFailedTx({ from: seller.address, to: market.address, exitCode: 412 });

    testing.setNow(now + 7200);
    val expire = market.sendOfferExpire(seller.address, 5, item.address, 8);
    expect(expire).toHaveSuccessfulTx({ from: seller.address, to: market.address });
    expect(market.offerData(8)!.phase).toEqual(OFFER_EXPIRED);
}

get fun `test decline cannot target another item's offer`() {
    val owner = testing.treasury("owner");
    val itemA = testing.treasury("item-a");
    val itemB = testing.treasury("item-b");
    val seller = testing.treasury("seller");
    val buyer = testing.treasury("buyer");
    val market = deployMarket(owner.address);
    escrowListing(market, itemA.address, seller.address, grams("10"), 0);
    escrowListing(market, itemB.address, seller.address, grams("10"), 0);

    val now = testing.getNow();
    market.sendOfferCreate(buyer.address, 1, itemB.address, grams("5"), now + 3600, 0, buyer.address, 7, { value: grams("5") });

    // The seller owns a listing (item A) but must not be able to decline the
    // offer that belongs to item B by passing their own listing.
    val wrongItem = market.sendOfferDecline(seller.address, 2, itemA.address, 7);
    expect(wrongItem).toHaveFailedTx({ from: seller.address, to: market.address, exitCode: 404 });
    expect(market.offerData(7)!.phase).toEqual(OFFER_PENDING);

    val correct = market.sendOfferDecline(seller.address, 3, itemB.address, 7);
    expect(correct).toHaveSuccessfulTx({ from: seller.address, to: market.address });
    expect(market.offerData(7)!.phase).toEqual(OFFER_DECLINED);
}

get fun `test offer create rejects a zero expiry`() {
    val owner = testing.treasury("owner");
    val item = testing.treasury("item");
    val buyer = testing.treasury("buyer");
    val market = deployMarket(owner.address);

    val bad = market.sendOfferCreate(buyer.address, 1, item.address, grams("5"), 0, 0, buyer.address, 7, { value: grams("5") });
    expect(bad).toHaveFailedTx({
        from: buyer.address,
        to: market.address,
        exitCode: 410, // ERROR_BAD_CONFIG
    });
}
