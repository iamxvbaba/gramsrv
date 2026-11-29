package admin

import (
	"context"

	nameauctionapp "telesrv/internal/app/nameauction"
	"telesrv/internal/domain"
)

// OpenNameAuction opens a collectible name auction.
func (s *Service) OpenNameAuction(ctx context.Context, req nameauctionapp.OpenRequest) (domain.NameAuction, error) {
	if s == nil || s.nameAuctions == nil {
		return domain.NameAuction{}, domain.ErrNameAuctionInvalid
	}
	return s.nameAuctions.Open(ctx, req)
}

// BidNameAuction records a bid.
func (s *Service) BidNameAuction(ctx context.Context, auctionID int64, bidderAddress string, amount int64) (domain.NameAuction, error) {
	if s == nil || s.nameAuctions == nil {
		return domain.NameAuction{}, domain.ErrNameAuctionInvalid
	}
	return s.nameAuctions.Bid(ctx, auctionID, bidderAddress, amount)
}

// SettleNameAuction finalizes an auction and assigns the name to the winner.
func (s *Service) SettleNameAuction(ctx context.Context, auctionID int64) (domain.NameAuction, error) {
	if s == nil || s.nameAuctions == nil {
		return domain.NameAuction{}, domain.ErrNameAuctionInvalid
	}
	return s.nameAuctions.Settle(ctx, auctionID)
}

// NameAuction returns one auction.
func (s *Service) NameAuction(ctx context.Context, auctionID int64) (domain.NameAuction, bool, error) {
	if s == nil || s.nameAuctions == nil {
		return domain.NameAuction{}, false, domain.ErrNameAuctionInvalid
	}
	return s.nameAuctions.Info(ctx, auctionID)
}

// ListNameAuctions returns auctions, optionally filtered by kind.
func (s *Service) ListNameAuctions(ctx context.Context, kind domain.NameAuctionKind, limit int) ([]domain.NameAuction, error) {
	if s == nil || s.nameAuctions == nil {
		return nil, domain.ErrNameAuctionInvalid
	}
	return s.nameAuctions.List(ctx, kind, limit)
}

// NameAuctionBids returns an auction's bids, newest first.
func (s *Service) NameAuctionBids(ctx context.Context, auctionID int64, limit int) ([]domain.NameAuctionBid, error) {
	if s == nil || s.nameAuctions == nil {
		return nil, domain.ErrNameAuctionInvalid
	}
	return s.nameAuctions.Bids(ctx, auctionID, limit)
}
