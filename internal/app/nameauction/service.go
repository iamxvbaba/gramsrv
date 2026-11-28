// Package nameauction runs collectible username and +888 number auctions on a
// ton.AuctionChain. It validates the name, delegates bidding and settlement to
// the chain, and hands the name to the winner through an Assigner, so the
// ownership registry is updated exactly once the auction settles on-chain.
package nameauction

import (
	"context"
	"errors"
	"strings"
	"time"

	"telesrv/internal/domain"
	"telesrv/internal/ton"
)

// Kind distinguishes a collectible username from a +888 number.
type Kind string

const (
	KindUsername Kind = "username"
	KindPhone    Kind = "phone"
	// DefaultDuration is the auction length when a request does not set one.
	DefaultDuration = 7 * 24 * time.Hour
)

// ErrNameAuctionInvalid reports a malformed auction request.
var ErrNameAuctionInvalid = errors.New("name auction request invalid")

// OpenRequest opens an auction for a name.
type OpenRequest struct {
	Name          string
	Kind          Kind
	MinBidNanoton int64
	OwnerAddress  string
	Duration      time.Duration
}

// Assigner receives the settled name and its winner address. It is how the
// ownership registry (usernames or phones) learns the outcome.
type Assigner interface {
	AssignName(ctx context.Context, name, winnerAddress string) error
}

// Service orchestrates name auctions.
type Service struct {
	chain    ton.AuctionChain
	assigner Assigner
	now      func() time.Time
}

// Option configures the service.
type Option func(*Service)

// WithAssigner sets the settlement callback.
func WithAssigner(a Assigner) Option { return func(s *Service) { s.assigner = a } }

// WithClock overrides the clock (tests).
func WithClock(now func() time.Time) Option { return func(s *Service) { s.now = now } }

// NewService builds the service.
func NewService(chain ton.AuctionChain, opts ...Option) *Service {
	s := &Service{chain: chain, now: time.Now}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s
}

// NormalizeName validates and canonicalizes a username or +888 number.
func NormalizeName(kind Kind, raw string) (string, error) {
	switch kind {
	case KindUsername:
		name := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(domain.NormalizeUsername(raw)), "@"))
		if !domain.ValidCollectibleUsername(name) {
			return "", ErrNameAuctionInvalid
		}
		return name, nil
	case KindPhone:
		phone := domain.NormalizeCollectiblePhone(raw)
		if !domain.ValidCollectiblePhone(phone) {
			return "", ErrNameAuctionInvalid
		}
		return phone, nil
	default:
		return "", ErrNameAuctionInvalid
	}
}

// Open starts an auction.
func (s *Service) Open(ctx context.Context, req OpenRequest) (ton.Auction, error) {
	if s == nil || s.chain == nil {
		return ton.Auction{}, ErrNameAuctionInvalid
	}
	name, err := NormalizeName(req.Kind, req.Name)
	if err != nil {
		return ton.Auction{}, err
	}
	if req.MinBidNanoton < 0 {
		return ton.Auction{}, ErrNameAuctionInvalid
	}
	duration := req.Duration
	if duration <= 0 {
		duration = DefaultDuration
	}
	return s.chain.CreateAuction(ctx, ton.AuctionCreateRequest{
		Name:   name,
		MinBid: req.MinBidNanoton,
		Owner:  req.OwnerAddress,
		Ends:   s.now().Add(duration),
	})
}

// Bid places a bid.
func (s *Service) Bid(ctx context.Context, auctionID int64, bidderAddress string, amount int64) (ton.Auction, error) {
	if s == nil || s.chain == nil || auctionID <= 0 || amount <= 0 || bidderAddress == "" {
		return ton.Auction{}, ErrNameAuctionInvalid
	}
	return s.chain.BidAuction(ctx, auctionID, bidderAddress, amount, s.now())
}

// Settle finalizes an auction and assigns the name to the winner.
func (s *Service) Settle(ctx context.Context, auctionID int64) (ton.Auction, error) {
	if s == nil || s.chain == nil || auctionID <= 0 {
		return ton.Auction{}, ErrNameAuctionInvalid
	}
	auction, err := s.chain.SettleAuction(ctx, auctionID, s.now())
	if err != nil {
		return ton.Auction{}, err
	}
	if auction.HighestBidder != "" && s.assigner != nil {
		if err := s.assigner.AssignName(ctx, auction.Name, auction.HighestBidder); err != nil {
			return ton.Auction{}, err
		}
	}
	return auction, nil
}

// Info returns one auction.
func (s *Service) Info(ctx context.Context, auctionID int64) (ton.Auction, bool, error) {
	if s == nil || s.chain == nil {
		return ton.Auction{}, false, nil
	}
	return s.chain.Auction(ctx, auctionID)
}

// Bids lists an auction's bids, newest first.
func (s *Service) Bids(ctx context.Context, auctionID int64, limit int) ([]ton.AuctionBid, error) {
	if s == nil || s.chain == nil {
		return nil, ErrNameAuctionInvalid
	}
	return s.chain.Bids(ctx, auctionID, limit)
}
