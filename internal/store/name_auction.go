package store

import (
	"context"

	"telesrv/internal/domain"
)

// NameAuctionStore persists collectible username and +888 number auctions.
type NameAuctionStore interface {
	// CreateNameAuction opens an auction, refusing a second live auction for the
	// same name.
	CreateNameAuction(ctx context.Context, req domain.NameAuctionCreateRequest) (domain.NameAuction, error)
	// BidNameAuction records a bid that beats the minimum and the current leader.
	BidNameAuction(ctx context.Context, req domain.NameAuctionBidRequest) (domain.NameAuction, error)
	// SettleNameAuction finalizes an ended auction and returns the winner.
	SettleNameAuction(ctx context.Context, req domain.NameAuctionSettleRequest) (domain.NameAuction, error)
	// NameAuction returns one auction.
	NameAuction(ctx context.Context, auctionID int64) (domain.NameAuction, bool, error)
	// NameAuctionByName returns the auction for a canonical name.
	NameAuctionByName(ctx context.Context, name string) (domain.NameAuction, bool, error)
	// ListNameAuctions returns auctions, optionally filtered by kind.
	ListNameAuctions(ctx context.Context, kind domain.NameAuctionKind, limit int) ([]domain.NameAuction, error)
	// NameAuctionBids returns an auction's bids, newest first.
	NameAuctionBids(ctx context.Context, auctionID int64, limit int) ([]domain.NameAuctionBid, error)
}
