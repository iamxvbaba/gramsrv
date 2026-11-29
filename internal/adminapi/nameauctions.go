package adminapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	nameauctionapp "telesrv/internal/app/nameauction"
	"telesrv/internal/domain"
	"telesrv/internal/ton"
)

// validAuctionAddress accepts a non-empty, parseable TON address. Auctions are
// admin bookkeeping, so a malformed address must not be stored as-is.
func validAuctionAddress(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false
	}
	_, err := ton.ParseAddress(raw)
	return err == nil
}

// nameAuctionService is the optional admin surface for name auctions. It is
// type-asserted off Service so a deployment without the auction engine keeps
// working and the main interface stays small.
type nameAuctionService interface {
	OpenNameAuction(ctx context.Context, req nameauctionapp.OpenRequest) (domain.NameAuction, error)
	BidNameAuction(ctx context.Context, auctionID int64, bidderAddress string, amount int64) (domain.NameAuction, error)
	SettleNameAuction(ctx context.Context, auctionID int64) (domain.NameAuction, error)
	NameAuction(ctx context.Context, auctionID int64) (domain.NameAuction, bool, error)
	ListNameAuctions(ctx context.Context, kind domain.NameAuctionKind, limit int) ([]domain.NameAuction, error)
	NameAuctionBids(ctx context.Context, auctionID int64, limit int) ([]domain.NameAuctionBid, error)
}

func (s *Server) nameAuctions() (nameAuctionService, bool) {
	svc, ok := s.svc.(nameAuctionService)
	return svc, ok
}

func (s *Server) nameAuctionsUnavailable(w http.ResponseWriter) {
	writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "name auctions unavailable"})
}

type openNameAuctionRequest struct {
	Kind            string `json:"kind"`
	Name            string `json:"name"`
	MinBidNanoton   int64  `json:"min_bid_nanoton"`
	OwnerAddress    string `json:"owner_address"`
	DurationSeconds int    `json:"duration_seconds"`
	CommandKey      string `json:"command_key"`
}

func (s *Server) handleOpenNameAuction(w http.ResponseWriter, r *http.Request) {
	var req openNameAuctionRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	svc, ok := s.nameAuctions()
	if !ok {
		s.nameAuctionsUnavailable(w)
		return
	}
	if owner := strings.TrimSpace(req.OwnerAddress); owner != "" && !validAuctionAddress(owner) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid owner address"})
		return
	}
	auction, err := svc.OpenNameAuction(r.Context(), nameauctionapp.OpenRequest{
		Kind:          domain.NameAuctionKind(strings.TrimSpace(req.Kind)),
		Name:          req.Name,
		MinBidNanoton: req.MinBidNanoton,
		OwnerAddress:  req.OwnerAddress,
		Duration:      time.Duration(req.DurationSeconds) * time.Second,
		CommandKey:    req.CommandKey,
	})
	if err != nil {
		writeNameAuctionError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"auction": nameAuctionResponse(auction)})
}

type nameAuctionBidRequest struct {
	AuctionID     int64  `json:"auction_id"`
	BidderAddress string `json:"bidder_address"`
	AmountNanoton int64  `json:"amount_nanoton"`
}

func (s *Server) handleBidNameAuction(w http.ResponseWriter, r *http.Request) {
	var req nameAuctionBidRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	svc, ok := s.nameAuctions()
	if !ok {
		s.nameAuctionsUnavailable(w)
		return
	}
	if !validAuctionAddress(req.BidderAddress) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid bidder address"})
		return
	}
	auction, err := svc.BidNameAuction(r.Context(), req.AuctionID, req.BidderAddress, req.AmountNanoton)
	if err != nil {
		writeNameAuctionError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"auction": nameAuctionResponse(auction)})
}

type settleNameAuctionRequest struct {
	AuctionID int64 `json:"auction_id"`
}

func (s *Server) handleSettleNameAuction(w http.ResponseWriter, r *http.Request) {
	var req settleNameAuctionRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	svc, ok := s.nameAuctions()
	if !ok {
		s.nameAuctionsUnavailable(w)
		return
	}
	auction, err := svc.SettleNameAuction(r.Context(), req.AuctionID)
	if err != nil {
		writeNameAuctionError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"auction": nameAuctionResponse(auction)})
}

func (s *Server) handleNameAuctions(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	kind := domain.NameAuctionKind(strings.TrimSpace(query.Get("kind")))
	if kind != "" && kind != domain.NameAuctionKindUsername && kind != domain.NameAuctionKindPhone {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid kind"})
		return
	}
	limit, ok := optionalQueryInt(w, query, "limit")
	if !ok {
		return
	}
	svc, ok := s.nameAuctions()
	if !ok {
		s.nameAuctionsUnavailable(w)
		return
	}
	auctions, err := svc.ListNameAuctions(r.Context(), kind, limit)
	if err != nil {
		writeNameAuctionError(w, err)
		return
	}
	rows := make([]map[string]any, 0, len(auctions))
	for _, auction := range auctions {
		rows = append(rows, nameAuctionResponse(auction))
	}
	writeJSON(w, http.StatusOK, map[string]any{"auctions": rows})
}

func (s *Server) handleNameAuction(w http.ResponseWriter, r *http.Request) {
	id, ok := moderationPathID(w, r, "id")
	if !ok {
		return
	}
	svc, ok := s.nameAuctions()
	if !ok {
		s.nameAuctionsUnavailable(w)
		return
	}
	auction, found, err := svc.NameAuction(r.Context(), id)
	if err != nil {
		writeNameAuctionError(w, err)
		return
	}
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]any{"found": false})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"found": true, "auction": nameAuctionResponse(auction)})
}

func (s *Server) handleNameAuctionBids(w http.ResponseWriter, r *http.Request) {
	id, ok := moderationPathID(w, r, "id")
	if !ok {
		return
	}
	limit, ok := optionalQueryInt(w, r.URL.Query(), "limit")
	if !ok {
		return
	}
	svc, ok := s.nameAuctions()
	if !ok {
		s.nameAuctionsUnavailable(w)
		return
	}
	bids, err := svc.NameAuctionBids(r.Context(), id, limit)
	if err != nil {
		writeNameAuctionError(w, err)
		return
	}
	rows := make([]map[string]any, 0, len(bids))
	for _, bid := range bids {
		rows = append(rows, map[string]any{
			"id": bid.ID, "auction_id": bid.AuctionID, "bidder_address": bid.BidderAddress,
			"amount_nanoton": bid.AmountNanoton, "date": bid.Date.Unix(),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"bids": rows})
}

func nameAuctionResponse(a domain.NameAuction) map[string]any {
	out := map[string]any{
		"id": a.ID, "kind": string(a.Kind), "name": a.Name, "min_bid_nanoton": a.MinBidNanoton,
		"highest_bid_nanoton": a.HighestBid, "highest_bidder": a.HighestBidder,
		"owner_address": a.OwnerAddress, "settled": a.Settled,
	}
	if !a.EndsAt.IsZero() {
		out["ends_at"] = a.EndsAt.Unix()
	}
	if a.Settled && !a.SettledAt.IsZero() {
		out["settled_at"] = a.SettledAt.Unix()
	}
	return out
}

func writeNameAuctionError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, domain.ErrNameAuctionNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "auction not found"})
	case errors.Is(err, domain.ErrNameAuctionAlreadyOpen):
		writeJSON(w, http.StatusConflict, map[string]string{"error": "auction already open"})
	case errors.Is(err, domain.ErrNameAuctionClosed):
		writeJSON(w, http.StatusConflict, map[string]string{"error": "auction closed"})
	case errors.Is(err, domain.ErrNameAuctionBidTooLow):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bid too low"})
	case errors.Is(err, domain.ErrNameAuctionInvalid):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request"})
	default:
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
	}
}
