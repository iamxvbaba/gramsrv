// Package nameauction runs collectible username and +888 number auctions. It
// validates the name, persists bids and settlement through a store, and hands
// the settled name to the winner through an Assigner, so the ownership registry
// is updated exactly once an auction settles.
package nameauction

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"telesrv/internal/domain"
	"telesrv/internal/store"
	"telesrv/internal/ton"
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

// Assigner receives a settled auction and hands the name to its winner. It is
// how the ownership registry (usernames or phones) learns the outcome; the full
// auction is passed so the assigner can key on the kind and derive a stable
// idempotency key.
type Assigner interface {
	AssignName(ctx context.Context, auction domain.NameAuction) error
}

// Service orchestrates name auctions.
type Service struct {
	store    store.NameAuctionStore
	assigner Assigner
	escrow   *Escrow
	now      func() time.Time
}

// Option configures the service.
type Option func(*Service)

// WithStore injects the auction store. It is required.
func WithStore(s store.NameAuctionStore) Option { return func(svc *Service) { svc.store = s } }

// WithAssigner sets the settlement callback.
func WithAssigner(a Assigner) Option { return func(svc *Service) { svc.assigner = a } }

// WithEscrow wires the optional on-chain auction escrow. A nil or unconfigured
// escrow keeps auctions as server-side bookkeeping.
func WithEscrow(e *Escrow) Option { return func(svc *Service) { svc.escrow = e } }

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
	created, err := s.store.CreateNameAuction(ctx, domain.NameAuctionCreateRequest{
		Kind:          req.Kind,
		Name:          name,
		MinBidNanoton: req.MinBidNanoton,
		OwnerAddress:  req.OwnerAddress,
		EndsAt:        s.now().Add(duration),
		CommandKey:    req.CommandKey,
	})
	if err != nil {
		return domain.NameAuction{}, err
	}
	if s.escrow.Configured() {
		// Escrow the auction on chain. The row already exists; if the chain call
		// fails it is returned so the operator sees it, and Reconcile retries.
		if err := s.escrow.Open(ctx, created); err != nil {
			return created, err
		}
	}
	return created, nil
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

// Settle finalizes an auction, settles its on-chain escrow when configured, and
// assigns the name to the winner.
func (s *Service) Settle(ctx context.Context, auctionID int64) (domain.NameAuction, error) {
	if s == nil || s.store == nil {
		return domain.NameAuction{}, domain.ErrNameAuctionInvalid
	}
	auction, err := s.store.SettleNameAuction(ctx, domain.NameAuctionSettleRequest{AuctionID: auctionID, Date: s.now()})
	if err != nil {
		return domain.NameAuction{}, err
	}
	// Release the escrowed bid on chain before the name is handed over. A
	// contract that reports the auction already closed (settled elsewhere, or not
	// yet ended) is treated as converged; any other failure stops the assign so a
	// name is never handed out before its escrow is released.
	if s.escrow.Configured() {
		if err := s.escrow.Settle(ctx, auction); err != nil && !errors.Is(err, ton.ErrAuctionClosed) {
			return domain.NameAuction{}, err
		}
	}
	if auction.HighestBidder != "" && s.assigner != nil {
		if err := s.assigner.AssignName(ctx, auction); err != nil {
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

// Reconcile converges one auction's server bookkeeping with its on-chain escrow:
// it opens the auction on chain if absent, mirrors on-chain bids that beat the
// local leader, and settles the escrow for a locally settled auction. It is a
// no-op when no contract is configured.
func (s *Service) Reconcile(ctx context.Context, auctionID int64) (domain.NameAuction, error) {
	if s == nil || s.store == nil {
		return domain.NameAuction{}, domain.ErrNameAuctionInvalid
	}
	auction, found, err := s.store.NameAuction(ctx, auctionID)
	if err != nil || !found {
		return auction, err
	}
	if !s.escrow.Configured() {
		return auction, nil
	}
	onchain, exists, err := s.escrow.Read(ctx, auction.Name)
	if err != nil {
		return auction, err
	}
	if !exists {
		if auction.Settled {
			// A locally settled auction with no chain escrow has nothing to
			// release (it was opened before the contract was configured).
			return auction, nil
		}
		if err := s.escrow.Open(ctx, auction); err != nil {
			return auction, err
		}
		return auction, nil
	}
	// Mirror on-chain bids that beat the local leader, but only while the auction
	// is still open: the store refuses a bid on a closed auction.
	if auction.Open(s.now()) {
		if auction, err = s.mirrorBids(ctx, auction, onchain); err != nil {
			return auction, err
		}
	}
	if auction.Settled && !onchain.Settled {
		if err := s.escrow.Settle(ctx, auction); err != nil && !errors.Is(err, ton.ErrAuctionClosed) {
			return auction, err
		}
	}
	return auction, nil
}

// mirrorBids imports the on-chain bid ladder into the store. It prefers the full
// ladder (ReadBids) and falls back to the highest-bid projection when the backend
// has no event index.
func (s *Service) mirrorBids(ctx context.Context, auction domain.NameAuction, onchain ton.Auction) (domain.NameAuction, error) {
	highest := auction.HighestBid
	bids, err := s.escrow.ReadBids(ctx, auction.Name, 100)
	if err != nil {
		if !errors.Is(err, ton.ErrUnavailable) {
			return auction, err
		}
		if onchain.HighestBid > highest && onchain.HighestBidder != "" {
			return s.recordMirroredBid(ctx, auction.ID, onchain.HighestBidder, onchain.HighestBid)
		}
		return auction, nil
	}
	// bids are newest-first; replay oldest-first so each recorded bid beats the
	// previous one.
	for i := len(bids) - 1; i >= 0; i-- {
		b := bids[i]
		if b.Amount <= highest || b.Bidder == "" {
			continue
		}
		updated, berr := s.recordMirroredBid(ctx, auction.ID, b.Bidder, b.Amount)
		if berr != nil {
			return auction, berr
		}
		auction, highest = updated, b.Amount
	}
	return auction, nil
}

// recordMirroredBid records one on-chain bid, treating a too-low refusal (a tie
// already stored) as already converged.
func (s *Service) recordMirroredBid(ctx context.Context, auctionID int64, bidder string, amount int64) (domain.NameAuction, error) {
	auction, err := s.store.BidNameAuction(ctx, domain.NameAuctionBidRequest{
		AuctionID: auctionID, BidderAddress: bidder, AmountNanoton: amount, Date: s.now(),
		CommandKey: fmt.Sprintf("onchain:%d:%s:%d", auctionID, bidder, amount),
	})
	if err == nil {
		return auction, nil
	}
	if !errors.Is(err, domain.ErrNameAuctionBidTooLow) {
		return domain.NameAuction{}, err
	}
	current, found, ferr := s.store.NameAuction(ctx, auctionID)
	if ferr != nil {
		return domain.NameAuction{}, ferr
	}
	if !found {
		return domain.NameAuction{}, domain.ErrNameAuctionNotFound
	}
	return current, nil
}
