package memory

import (
	"context"
	"sort"
	"sync"
	"time"

	"telesrv/internal/domain"
	"telesrv/internal/store"
)

// NameAuctionStore is the in-memory store.NameAuctionStore.
type NameAuctionStore struct {
	mu       sync.Mutex
	nextID   int64
	nextBid  int64
	auctions map[int64]*domain.NameAuction
	byName   map[string]int64
	bids     map[int64][]domain.NameAuctionBid
}

var _ store.NameAuctionStore = (*NameAuctionStore)(nil)

func NewNameAuctionStore() *NameAuctionStore {
	return &NameAuctionStore{auctions: map[int64]*domain.NameAuction{}, byName: map[string]int64{}, bids: map[int64][]domain.NameAuctionBid{}}
}

func (s *NameAuctionStore) CreateNameAuction(_ context.Context, req domain.NameAuctionCreateRequest) (domain.NameAuction, error) {
	if req.Name == "" || req.MinBidNanoton < 0 || req.EndsAt.IsZero() || !validNameAuctionKind(req.Kind) {
		return domain.NameAuction{}, domain.ErrNameAuctionInvalid
	}
	now := time.Now().UTC()
	s.mu.Lock()
	defer s.mu.Unlock()
	if id, ok := s.byName[req.Name]; ok {
		if existing := s.auctions[id]; existing != nil && !existing.Settled {
			return domain.NameAuction{}, domain.ErrNameAuctionAlreadyOpen
		}
	}
	s.nextID++
	auction := domain.NameAuction{
		ID: s.nextID, Kind: req.Kind, Name: req.Name, MinBidNanoton: req.MinBidNanoton,
		OwnerAddress: req.OwnerAddress, EndsAt: req.EndsAt.UTC(), CreatedAt: now,
	}
	s.auctions[auction.ID] = &auction
	s.byName[auction.Name] = auction.ID
	return auction, nil
}

func (s *NameAuctionStore) BidNameAuction(_ context.Context, req domain.NameAuctionBidRequest) (domain.NameAuction, error) {
	if req.AuctionID <= 0 || req.BidderAddress == "" || req.AmountNanoton <= 0 {
		return domain.NameAuction{}, domain.ErrNameAuctionInvalid
	}
	now := req.Date.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	auction := s.auctions[req.AuctionID]
	if auction == nil {
		return domain.NameAuction{}, domain.ErrNameAuctionNotFound
	}
	if !auction.Open(now) {
		return domain.NameAuction{}, domain.ErrNameAuctionClosed
	}
	if req.AmountNanoton < auction.MinBidNanoton || req.AmountNanoton <= auction.HighestBid {
		return domain.NameAuction{}, domain.ErrNameAuctionBidTooLow
	}
	auction.HighestBid = req.AmountNanoton
	auction.HighestBidder = req.BidderAddress
	s.nextBid++
	s.bids[auction.ID] = append(s.bids[auction.ID], domain.NameAuctionBid{
		ID: s.nextBid, AuctionID: auction.ID, BidderAddress: req.BidderAddress, AmountNanoton: req.AmountNanoton, Date: now,
	})
	return *auction, nil
}

func (s *NameAuctionStore) SettleNameAuction(_ context.Context, req domain.NameAuctionSettleRequest) (domain.NameAuction, error) {
	if req.AuctionID <= 0 {
		return domain.NameAuction{}, domain.ErrNameAuctionInvalid
	}
	now := req.Date.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	auction := s.auctions[req.AuctionID]
	if auction == nil {
		return domain.NameAuction{}, domain.ErrNameAuctionNotFound
	}
	if auction.Settled || now.Before(auction.EndsAt) {
		return domain.NameAuction{}, domain.ErrNameAuctionClosed
	}
	auction.Settled = true
	auction.SettledAt = now
	if auction.HighestBidder != "" {
		auction.OwnerAddress = auction.HighestBidder
	}
	return *auction, nil
}

func (s *NameAuctionStore) NameAuction(_ context.Context, auctionID int64) (domain.NameAuction, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	auction := s.auctions[auctionID]
	if auction == nil {
		return domain.NameAuction{}, false, nil
	}
	return *auction, true, nil
}

func (s *NameAuctionStore) NameAuctionByName(_ context.Context, name string) (domain.NameAuction, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, ok := s.byName[name]
	if !ok {
		return domain.NameAuction{}, false, nil
	}
	auction := s.auctions[id]
	if auction == nil {
		return domain.NameAuction{}, false, nil
	}
	return *auction, true, nil
}

func (s *NameAuctionStore) ListNameAuctions(_ context.Context, kind domain.NameAuctionKind, limit int) ([]domain.NameAuction, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]domain.NameAuction, 0)
	for _, auction := range s.auctions {
		if kind != "" && auction.Kind != kind {
			continue
		}
		out = append(out, *auction)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (s *NameAuctionStore) NameAuctionBids(_ context.Context, auctionID int64, limit int) ([]domain.NameAuctionBid, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.auctions[auctionID]; !ok {
		return nil, domain.ErrNameAuctionNotFound
	}
	list := append([]domain.NameAuctionBid(nil), s.bids[auctionID]...)
	sort.Slice(list, func(i, j int) bool { return list[i].ID > list[j].ID })
	if len(list) > limit {
		list = list[:limit]
	}
	return list, nil
}

func validNameAuctionKind(kind domain.NameAuctionKind) bool {
	return kind == domain.NameAuctionKindUsername || kind == domain.NameAuctionKindPhone
}
