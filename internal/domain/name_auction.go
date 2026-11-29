package domain

import (
	"errors"
	"time"
)

// Collectible name auctions run for usernames and +888 numbers. The auction
// state is persisted server-side; settlement hands the name to the winning
// bidder through the ownership registry, and the TON escrow is settled
// separately (see internal/app/nameauction).
type NameAuctionKind string

const (
	NameAuctionKindUsername NameAuctionKind = "username"
	NameAuctionKindPhone    NameAuctionKind = "phone"
)

var (
	ErrNameAuctionNotFound    = errors.New("name auction not found")
	ErrNameAuctionClosed      = errors.New("name auction closed")
	ErrNameAuctionBidTooLow   = errors.New("name auction bid too low")
	ErrNameAuctionInvalid     = errors.New("name auction invalid")
	ErrNameAuctionAlreadyOpen = errors.New("name auction already open")
)

// NameAuction is one persisted name auction.
type NameAuction struct {
	ID            int64
	Kind          NameAuctionKind
	Name          string
	MinBidNanoton int64
	HighestBid    int64
	HighestBidder string
	OwnerAddress  string
	EndsAt        time.Time
	Settled       bool
	SettledAt     time.Time
	CreatedAt     time.Time
}

// Open reports whether the auction still accepts bids at now.
func (a NameAuction) Open(now time.Time) bool {
	return !a.Settled && now.Before(a.EndsAt)
}

// NameAuctionBid is one bid on an auction.
type NameAuctionBid struct {
	ID            int64
	AuctionID     int64
	BidderAddress string
	AmountNanoton int64
	Date          time.Time
}

// NameAuctionCreateRequest opens an auction for a name.
type NameAuctionCreateRequest struct {
	Kind          NameAuctionKind
	Name          string
	MinBidNanoton int64
	OwnerAddress  string
	EndsAt        time.Time
	CommandKey    string
}

// NameAuctionBidRequest places a bid.
type NameAuctionBidRequest struct {
	AuctionID     int64
	BidderAddress string
	AmountNanoton int64
	Date          time.Time
	CommandKey    string
}

// NameAuctionSettleRequest finalizes an auction.
type NameAuctionSettleRequest struct {
	AuctionID int64
	Date      time.Time
}
