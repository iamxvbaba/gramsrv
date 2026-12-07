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
// assigns the name to the winner. It is resumable: a retry after a failed chain
// release or assignment finds the row already settled and still reaches both
// steps, so the winner is never stranded.
func (s *Service) Settle(ctx context.Context, auctionID int64) (domain.NameAuction, error) {
	if s == nil || s.store == nil {
		return domain.NameAuction{}, domain.ErrNameAuctionInvalid
	}
	auction, err := s.store.SettleNameAuction(ctx, domain.NameAuctionSettleRequest{AuctionID: auctionID, Date: s.now()})
	if err != nil {
		if !errors.Is(err, domain.ErrNameAuctionClosed) {
			return domain.NameAuction{}, err
		}
		// Already settled (a resumed retry), or not yet ended. Reload: only a
		// settled row continues to the escrow release and the assignment.
		current, found, ferr := s.store.NameAuction(ctx, auctionID)
		if ferr != nil {
			return domain.NameAuction{}, ferr
		}
		if !found || !current.Settled {
			return domain.NameAuction{}, err
		}
		auction = current
	}
	return s.finalize(ctx, auction)
}

// finalize releases the on-chain escrow and hands the name to the winner. It is
// safe to run more than once: the escrow release is skipped when the auction is
// already settled on chain, and the registry transfer is keyed by auction id.
func (s *Service) finalize(ctx context.Context, auction domain.NameAuction) (domain.NameAuction, error) {
	if s.escrow.Configured() {
		onchain, exists, err := s.escrow.Read(ctx, auction.Name)
		if err != nil {
			return domain.NameAuction{}, err
		}
		if exists && !onchain.Settled {
			if err := s.escrow.Settle(ctx, auction); err != nil && !errors.Is(err, ton.ErrAuctionClosed) {
				return domain.NameAuction{}, err
			}
		}
	}
	if err := s.assign(ctx, auction); err != nil {
		return domain.NameAuction{}, err
	}
	return auction, nil
}

// assign hands the settled name to its winner when both a winner and an
// assigner exist.
func (s *Service) assign(ctx context.Context, auction domain.NameAuction) error {
	if auction.HighestBidder == "" || s.assigner == nil {
		return nil
	}
	return s.assigner.AssignName(ctx, auction)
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
			// No chain escrow (opened before the contract was configured); still
			// hand the name over so the winner is not stranded.
			if err := s.assign(ctx, auction); err != nil {
				return auction, err
			}
			return auction, nil
		}
		if !auction.Open(s.now()) {
			// The contract requires ends_at > now at open, so an auction that
			// ended before the escrow was configured can never be opened. Stop
			// re-sending the body (which would only be rejected, burning fees).
			return auction, nil
		}
		if err := s.escrow.Open(ctx, auction); err != nil {
			return auction, err
		}
		return auction, nil
	}
	// A settled on-chain auction under a locally open row means the name was
	// re-auctioned: the contract keeps settled auctions forever, so a second
	// auction for the same name cannot be opened on chain and degrades to
	// server-side bookkeeping (see docs/ton-network.md).
	if onchain.Settled && !auction.Settled {
		return auction, nil
	}
	// Mirror on-chain bids that beat the local leader, but only while the auction
	// is still open: the store refuses a bid on a closed auction.
	if auction.Open(s.now()) {
		if auction, err = s.mirrorBids(ctx, auction, onchain); err != nil {
			return auction, err
		}
	}
	if auction.Settled {
		if !onchain.Settled {
			if err := s.escrow.Settle(ctx, auction); err != nil && !errors.Is(err, ton.ErrAuctionClosed) {
				return auction, err
			}
		}
		if err := s.assign(ctx, auction); err != nil {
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
