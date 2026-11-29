package ton

import (
	"context"
	"errors"
	"time"
)

// Auction errors shared by the offline and on-chain implementations.
var (
	ErrAuctionNotFound     = errors.New("ton auction not found")
	ErrAuctionClosed       = errors.New("ton auction closed")
	ErrAuctionBidTooLow    = errors.New("ton auction bid too low")
	ErrAuctionInputInvalid = errors.New("ton auction input invalid")
)

// Auction is one on-chain name auction (a collectible username or +888 number).
type Auction struct {
	ID         int64
	Name       string
	MinBid     int64
	HighestBid int64
	// HighestBidder is the current leader's address.
	HighestBidder string
	// Owner is the address that receives the name if the auction ends with no bid.
	Owner     string
	EndTime   time.Time
	Settled   bool
	CreatedAt time.Time
}

// AuctionBid is one bid placed on an auction.
type AuctionBid struct {
	AuctionID int64
	Bidder    string
	Amount    int64
	Date      time.Time
}

// AuctionCreateRequest opens an auction for a name.
type AuctionCreateRequest struct {
	Name   string
	MinBid int64
	Owner  string
	Ends   time.Time
}

// AuctionChain is implemented by chains that host name auctions.
type AuctionChain interface {
	CreateAuction(ctx context.Context, req AuctionCreateRequest) (Auction, error)
	BidAuction(ctx context.Context, auctionID int64, bidder string, amount int64, now time.Time) (Auction, error)
	SettleAuction(ctx context.Context, auctionID int64, now time.Time) (Auction, error)
	Auction(ctx context.Context, auctionID int64) (Auction, bool, error)
	Bids(ctx context.Context, auctionID int64, limit int) ([]AuctionBid, error)
}
