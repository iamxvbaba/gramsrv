// Package nameauction runs collectible username and +888 number auctions. It
// validates the name, persists bids and settlement through a store, and hands
// the settled name to the winner through an Assigner, so the ownership registry
// is updated exactly once an auction settles.
package nameauction

import (
	"context"
	"strings"
	"time"

	"telesrv/internal/domain"
	"telesrv/internal/store"
)

// Kind mirrors domain.NameAuctionKind for callers that prefer string literals.
type Kind = domain.NameAuctionKind

const (
	KindUsername = domain.NameAuctionKindUsername
	KindPhone    = domain.NameAuctionKindPhone
	// DefaultDuration is the auction length when a request does not set one.
	DefaultDuration = 7 * 24 * time.Hour
)

// ErrNameAuctionInvalid is an alias for the domain error.
var ErrNameAuctionInvalid = domain.ErrNameAuctionInvalid

// OpenRequest opens an auction for a name.
type OpenRequest struct {
	Name          string
	Kind          domain.NameAuctionKind
	MinBidNanoton int64
	OwnerAddress  string
	Duration      time.Duration
	CommandKey    string
}

// Assigner receives the settled name and its winner address. It is how the
// ownership registry (usernames or phones) learns the outcome.
type Assigner interface {
	AssignName(ctx context.Context, name, winnerAddress string) error
}

// Service orchestrates name auctions.
type Service struct {
	store    store.NameAuctionStore
	assigner Assigner
	now      func() time.Time
}

// Option configures the service.
type Option func(*Service)

// WithStore injects the auction store. It is required.
func WithStore(s store.NameAuctionStore) Option { return func(svc *Service) { svc.store = s } }

// WithAssigner sets the settlement callback.
func WithAssigner(a Assigner) Option { return func(svc *Service) { svc.assigner = a } }

// WithClock overrides the clock (tests).
func WithClock(now func() time.Time) Option { return func(svc *Service) { svc.now = now } }

// NewService builds the service. A nil store panics: an unconfigured auction
// surface must be absent from the dependency set, not silently broken.
func NewService(opts ...Option) *Service {
	s := &Service{now: time.Now}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	if s.store == nil {
		panic("nameauction: missing store")
	}
	return s
}

// NormalizeName validates and canonicalizes a username or +888 number.
func NormalizeName(kind domain.NameAuctionKind, raw string) (string, error) {
	switch kind {
	case domain.NameAuctionKindUsername:
		name := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(domain.NormalizeUsername(raw)), "@"))
		if !domain.ValidCollectibleUsername(name) {
			return "", domain.ErrNameAuctionInvalid
		}
		return name, nil
	case domain.NameAuctionKindPhone:
		phone := domain.NormalizeCollectiblePhone(raw)
		if !domain.ValidCollectiblePhone(phone) {
			return "", domain.ErrNameAuctionInvalid
		}
		return phone, nil
	default:
		return "", domain.ErrNameAuctionInvalid
	}
}

// Open starts an auction.
func (s *Service) Open(ctx context.Context, req OpenRequest) (domain.NameAuction, error) {
	if s == nil || s.store == nil {
		return domain.NameAuction{}, domain.ErrNameAuctionInvalid
	}
	name, err := NormalizeName(req.Kind, req.Name)
	if err != nil {
		return domain.NameAuction{}, err
	}
	if req.MinBidNanoton < 0 {
		return domain.NameAuction{}, domain.ErrNameAuctionInvalid
	}
	duration := req.Duration
	if duration <= 0 {
		duration = DefaultDuration
	}
	return s.store.CreateNameAuction(ctx, domain.NameAuctionCreateRequest{
		Kind:          req.Kind,
		Name:          name,
		MinBidNanoton: req.MinBidNanoton,
		OwnerAddress:  req.OwnerAddress,
		EndsAt:        s.now().Add(duration),
		CommandKey:    req.CommandKey,
	})
}

// Bid places a bid.
func (s *Service) Bid(ctx context.Context, auctionID int64, bidderAddress string, amount int64) (domain.NameAuction, error) {
	if s == nil || s.store == nil {
		return domain.NameAuction{}, domain.ErrNameAuctionInvalid
	}
	return s.store.BidNameAuction(ctx, domain.NameAuctionBidRequest{
		AuctionID: auctionID, BidderAddress: bidderAddress, AmountNanoton: amount, Date: s.now(),
	})
}

// Settle finalizes an auction and assigns the name to the winner.
func (s *Service) Settle(ctx context.Context, auctionID int64) (domain.NameAuction, error) {
	if s == nil || s.store == nil {
		return domain.NameAuction{}, domain.ErrNameAuctionInvalid
	}
	auction, err := s.store.SettleNameAuction(ctx, domain.NameAuctionSettleRequest{AuctionID: auctionID, Date: s.now()})
	if err != nil {
		return domain.NameAuction{}, err
	}
	if auction.HighestBidder != "" && s.assigner != nil {
		if err := s.assigner.AssignName(ctx, auction.Name, auction.HighestBidder); err != nil {
			return domain.NameAuction{}, err
		}
	}
	return auction, nil
}

// Info returns one auction.
func (s *Service) Info(ctx context.Context, auctionID int64) (domain.NameAuction, bool, error) {
	if s == nil || s.store == nil {
		return domain.NameAuction{}, false, nil
	}
	return s.store.NameAuction(ctx, auctionID)
}

// InfoByName returns the auction for a canonical name.
func (s *Service) InfoByName(ctx context.Context, name string) (domain.NameAuction, bool, error) {
	if s == nil || s.store == nil {
		return domain.NameAuction{}, false, nil
	}
	return s.store.NameAuctionByName(ctx, strings.ToLower(strings.TrimSpace(name)))
}

// List returns auctions, optionally filtered by kind.
func (s *Service) List(ctx context.Context, kind domain.NameAuctionKind, limit int) ([]domain.NameAuction, error) {
	if s == nil || s.store == nil {
		return nil, domain.ErrNameAuctionInvalid
	}
	return s.store.ListNameAuctions(ctx, kind, limit)
}

// Bids lists an auction's bids, newest first.
func (s *Service) Bids(ctx context.Context, auctionID int64, limit int) ([]domain.NameAuctionBid, error) {
	if s == nil || s.store == nil {
		return nil, domain.ErrNameAuctionInvalid
	}
	return s.store.NameAuctionBids(ctx, auctionID, limit)
}
