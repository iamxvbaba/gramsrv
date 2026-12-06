package ton

import "context"

// Name-auction escrow read surface (docs/ton-abi-v2.md). The write bodies
// (BuildAuctionOpenBody/…/BuildAuctionSettleBody) are submitted through the
// custody-wallet send path; this is the read counterpart the reconciler needs to
// project on-chain escrow state back onto the server bookkeeping.

// AuctionV2GetMethod is the name-auction contract get-method that reports the
// escrow state of an auction, keyed by the name's 256-bit hash. It returns the
// tuple
//
//	(min_bid, ends_at, owner, highest_bid, highest_bidder, settled)
//
// mirroring the AuctionOpen body fields. A contract that does not implement it
// (or returns a different shape) reports the read as unavailable rather than
// inventing state.
const AuctionV2GetMethod = "get_auction"

// AuctionV2Backend is the read side of the configured name-auction escrow
// contract. The in-memory simulator and the live lite-client both implement it;
// an unconfigured chain reports AuctionAddress() == "".
type AuctionV2Backend interface {
	// AuctionAddress reports the configured auction contract, empty when none.
	AuctionAddress() string
	// AuctionV2ByHash returns the escrow auction for a name, keyed by its
	// sha256 hash. found=false when the contract is unconfigured or the name
	// has no auction on chain.
	AuctionV2ByHash(ctx context.Context, name string) (Auction, bool, error)
	// AuctionV2Bids returns an auction's on-chain bids, newest first. A backend
	// that cannot enumerate bids (the lite-client has no event index) reports
	// ErrUnavailable.
	AuctionV2Bids(ctx context.Context, name string, limit int) ([]AuctionBid, error)
}

// AuctionV2Configurer sets the auction contract address on a chain instance at
// startup, mirroring GiftMarketConfigurer/StakingConfigurer. Empty or invalid
// disables the escrow.
type AuctionV2Configurer interface {
	SetAuctionAddress(raw string)
}
