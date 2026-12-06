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
fun escrowListing(market: GiftMarket, item: address, seller: address, price: coins): SendResultList {
    val create = SaleCreate {
        queryId: 1,
        item,
        seller,
        price,
        offerMin: 0,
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

get fun `test marketplace list, reprice and buy`() {
    val owner = testing.treasury("owner");
    val item = testing.treasury("item");
    val seller = testing.treasury("seller");
    val buyer = testing.treasury("buyer");
    val market = deployMarket(owner.address);

    val listing = escrowListing(market, item.address, seller.address, grams("10"));
    expect(listing).toHaveSuccessfulTx({ from: item.address, to: market.address });

    val sale = market.saleData(item.address);
    expect(sale == null).toBeFalse();
    expect(sale!.seller).toEqual(seller.address);
    expect(sale!.price).toEqual(grams("10"));
    expect(sale!.phase).toEqual(SALE_ACTIVE);

    // A non-owner cannot reprice the listing.
    val bad = market.sendSaleChangePrice(buyer.address, 2, item.address, grams("20"));
    expect(bad).toHaveFailedTx({ from: buyer.address, to: market.address, exitCode: 401 });

    // The seller reprices, then a buyer buys at the new price.
    val reprice = market.sendSaleChangePrice(seller.address, 3, item.address, grams("15"));
    expect(reprice).toHaveSuccessfulTx({ from: seller.address, to: market.address });
    expect(market.saleData(item.address)!.price).toEqual(grams("15"));

    val buy = market.sendSaleBuy(buyer.address, 4, item.address, grams("15"), buyer.address, { value: grams("15") });
    expect(buy).toHaveSuccessfulTx({ from: buyer.address, to: market.address });
    expect(market.saleData(item.address)!.phase).toEqual(SALE_SOLD);
}

get fun `test marketplace offer create and buyer cancel`() {
    val owner = testing.treasury("owner");
    val item = testing.treasury("item");
    val seller = testing.treasury("seller");
    val buyer = testing.treasury("buyer");
    val market = deployMarket(owner.address);
    escrowListing(market, item.address, seller.address, grams("10"));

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

    val offer = market.offerData(7);
    expect(offer == null).toBeFalse();
    expect(offer!.amount).toEqual(grams("5"));
    expect(offer!.phase).toEqual(OFFER_PENDING);

    // The buyer cancels before expiry (fineBps 0): full refund.
    val cancel = market.sendOfferCancel(buyer.address, 2, item.address, 7, buyer.address);
    expect(cancel).toHaveSuccessfulTx({ from: buyer.address, to: market.address });
    expect(market.offerData(7)!.phase).toEqual(OFFER_CANCELLED);
}

get fun `test marketplace offer expires and refunds`() {
    val owner = testing.treasury("owner");
    val item = testing.treasury("item");
    val seller = testing.treasury("seller");
    val buyer = testing.treasury("buyer");
    val market = deployMarket(owner.address);
    escrowListing(market, item.address, seller.address, grams("10"));

    val now = testing.getNow();
    val create = market.sendOfferCreate(
        buyer.address,
        1,
        item.address,
        grams("10"),
        now + 3600,
        500, // 5% cancellation fine
        buyer.address,
        8,
        { value: grams("10") },
    );
    expect(create).toHaveSuccessfulTx({ from: buyer.address, to: market.address });

    // Nobody can expire an offer before its deadline.
    val early = market.sendOfferExpire(seller.address, 2, item.address, 8);
    expect(early).toHaveFailedTx({ from: seller.address, to: market.address, exitCode: 412 });

    // After the deadline, a third party may trigger the permissionless refund.
    testing.setNow(now + 7200);
    val expire = market.sendOfferExpire(seller.address, 3, item.address, 8);
    expect(expire).toHaveSuccessfulTx({ from: seller.address, to: market.address });
    expect(market.offerData(8)!.phase).toEqual(OFFER_EXPIRED);
}
