// SPDX-License-Identifier: Apache-2.0
// gramsrv name-auction escrow, ABI v2 (docs/ton-abi-v2.md).
//
// One configured contract hosts name auctions keyed by the name's 256-bit hash.
// It escrows bids; the winner is the highest bidder at settlement. The name
// itself is a server-side asset (usernames / +888 numbers), so settlement only
// releases the escrowed funds to the auction owner.
import "errors"
import "messages"
import "storage"

contract Auction {
    author: "gramsrv"
    version: "2.0.0"
    description: "gramsrv name-auction escrow (ABI v2)"
    incomingMessages: AllowedMessage
    storage: AuctionStorage
}

type AllowedMessage = AuctionOpen | AuctionBid | AuctionSettle

fun onInternalMessage(in: InMessage) {
    if (in.body.isEmpty()) {
        return; // top-up
    }
    val msg = lazy AllowedMessage.fromSlice(in.body);

    match (msg) {
        AuctionOpen => applyOpen(in.senderAddress, msg),
        AuctionBid => applyBid(in.senderAddress, in.valueCoins, msg),
        AuctionSettle => applySettle(msg),
        else => throw ERROR_UNKNOWN_OP,
    }
}

// Only the configured server owner may open an auction: opening names the
// payout owner, so an unauthenticated open would let anyone claim every bid.
fun applyOpen(sender: address, msg: AuctionOpen) {
    var storage = lazy AuctionStorage.load();
    assert (sender == storage.owner) throw ERROR_NOT_AUTHORIZED;
    assert (msg.owner == sender) throw ERROR_NOT_AUTHORIZED;
    assert (msg.endsAt > blockchain.now()) throw ERROR_BAD_END;

    var auctions = storage.auctions.load();
    assert (!auctions.exists(msg.nameHash)) throw ERROR_ALREADY_OPEN;
    auctions.set(msg.nameHash, AuctionState {
        owner: msg.owner,
        minBid: msg.minBid,
        highestBid: 0,
        highestBidder: null,
        endsAt: msg.endsAt,
        settled: false,
    });
    storage.auctions = auctions.toCell();
    storage.save();
}

fun applyBid(sender: address, valueCoins: coins, msg: AuctionBid) {
    // The bid must be funded: settlement pays it out of the contract balance.
    assert (valueCoins >= msg.amount) throw ERROR_INSUFFICIENT_VALUE;

    var storage = lazy AuctionStorage.load();
    var auctions = storage.auctions.load();
    val found = auctions.get(msg.nameHash);
    assert (found.isFound) throw ERROR_NOT_FOUND;
    var auction = found.loadValue();

    assert (!auction.settled && blockchain.now() < auction.endsAt) throw ERROR_CLOSED;
    assert (msg.amount >= auction.minBid && msg.amount > auction.highestBid) throw ERROR_BID_TOO_LOW;

    // Refund the previous leader out of the escrow.
    if (auction.highestBidder != null && auction.highestBid > 0) {
        pay(auction.highestBidder, auction.highestBid, msg.queryId);
    }
    // Return any overpayment so exactly the bid is escrowed.
    if (valueCoins > msg.amount) {
        pay(sender, valueCoins - msg.amount, msg.queryId);
    }

    auction.highestBid = msg.amount;
    auction.highestBidder = sender;
    auctions.set(msg.nameHash, auction);
    storage.auctions = auctions.toCell();
    storage.save();
}

fun applySettle(msg: AuctionSettle) {
    var storage = lazy AuctionStorage.load();
    var auctions = storage.auctions.load();
    val found = auctions.get(msg.nameHash);
    assert (found.isFound) throw ERROR_NOT_FOUND;
    var auction = found.loadValue();

    assert (!auction.settled && blockchain.now() >= auction.endsAt) throw ERROR_CLOSED;

    // Pay the escrowed winning bid to the auction owner.
    if (auction.highestBidder != null && auction.highestBid > 0) {
        pay(auction.owner, auction.highestBid, msg.queryId);
    }

    auction.settled = true;
    auctions.set(msg.nameHash, auction);
    storage.auctions = auctions.toCell();
    storage.save();
}

fun pay(dest: address, amount: coins, queryId: uint64) {
    if (amount <= 0) {
        return;
    }
    val payoutMessage = createMessage({
        bounce: false,
        dest,
        value: amount,
        body: Excesses { queryId },
    });
    payoutMessage.send(SEND_MODE_PAY_FEES_SEPARATELY);
}

get fun auctionData(nameHash: uint256): AuctionState? {
    val storage = AuctionStorage.load();
    val auctions = storage.auctions.load();
    val found = auctions.get(nameHash);
    if (!found.isFound) {
        return null;
    }
    return found.loadValue();
}

get fun owner(): address {
    return AuctionStorage.load().owner;
}
