import "@acton/emulation/network"
import "@acton/emulation/testing"
import "@acton/testing/expect"

import "../contracts/storage"
import "../wrappers/Auction.gen"

// These exit codes mirror contracts/errors.tolk.
const ERROR_CLOSED_CODE = 403
const ERROR_BID_TOO_LOW_CODE = 404

get fun `test auction open bid settle lifecycle`() {
    val owner = testing.treasury("owner");
    val bidder = testing.treasury("bidder");
    val latecomer = testing.treasury("latecomer");

    val auction = Auction.fromStorage(AuctionStorage.empty(owner.address));
    val deploy = auction.deploy(owner.address, { value: grams("1") });
    expect(deploy).toHaveSuccessfulDeploy({ to: auction.address });

    val nameHash = "collectible".sha256();
    val now = testing.getNow();

    val open = auction.sendAuctionOpen(
        owner.address,
        1,
        nameHash,
        grams("10"),
        now + 3600,
        owner.address,
        { value: grams("0.1") },
    );
    expect(open).toHaveSuccessfulTx({ from: owner.address, to: auction.address });

    val afterOpen = auction.auctionData(nameHash);
    expect(afterOpen == null).toBeFalse();
    val opened = afterOpen!;
    expect(opened.minBid).toEqual(grams("10"));
    expect(opened.settled).toBeFalse();
    expect(opened.highestBidder == null).toBeTrue();

    // A bid below the minimum is refused.
    val low = auction.sendAuctionBid(bidder.address, 2, nameHash, grams("5"), { value: grams("5") });
    expect(low).toHaveFailedTx({
        from: bidder.address,
        to: auction.address,
        exitCode: ERROR_BID_TOO_LOW_CODE,
    });

    // A valid bid is escrowed and becomes the leader.
    val bid = auction.sendAuctionBid(bidder.address, 3, nameHash, grams("20"), { value: grams("20") });
    expect(bid).toHaveSuccessfulTx({ from: bidder.address, to: auction.address });
    val afterBid = auction.auctionData(nameHash)!;
    expect(afterBid.highestBid).toEqual(grams("20"));
    expect(afterBid.highestBidder!).toEqual(bidder.address);

    // Settle before the end time is refused.
    val early = auction.sendAuctionSettle(latecomer.address, 4, nameHash, { value: grams("0.1") });
    expect(early).toHaveFailedTx({
        from: latecomer.address,
        to: auction.address,
        exitCode: ERROR_CLOSED_CODE,
    });

    // After the end, anyone may settle.
    testing.setNow(now + 7200);
    val settle = auction.sendAuctionSettle(latecomer.address, 5, nameHash, { value: grams("0.1") });
    expect(settle).toHaveSuccessfulTx({ from: latecomer.address, to: auction.address });
    expect(auction.auctionData(nameHash)!.settled).toBeTrue();
}

get fun `test reopening an existing auction is refused`() {
    val owner = testing.treasury("owner");
    val auction = Auction.fromStorage(AuctionStorage.empty(owner.address));
    auction.deploy(owner.address, { value: grams("1") });

    val nameHash = "dup".sha256();
    val now = testing.getNow();
    auction.sendAuctionOpen(owner.address, 1, nameHash, grams("1"), now + 3600, owner.address, { value: grams("0.1") });

    val again = auction.sendAuctionOpen(owner.address, 2, nameHash, grams("1"), now + 3600, owner.address, { value: grams("0.1") });
    expect(again).toHaveFailedTx({
        from: owner.address,
        to: auction.address,
        exitCode: 401, // ERROR_ALREADY_OPEN
    });
}
