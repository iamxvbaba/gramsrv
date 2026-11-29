package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"telesrv/internal/domain"
	"telesrv/internal/store"
	"telesrv/internal/store/postgres/sqlcgen"
)

// NameAuctionStore implements store.NameAuctionStore.
type NameAuctionStore struct {
	db sqlcgen.DBTX
}

var _ store.NameAuctionStore = (*NameAuctionStore)(nil)

func NewNameAuctionStore(db sqlcgen.DBTX) *NameAuctionStore {
	return &NameAuctionStore{db: db}
}

const nameAuctionColumns = `id,kind,name,min_bid_nanoton,highest_bid_nanoton,highest_bidder,owner_address,ends_at,settled,settled_at,created_at`

type nameAuctionScanner interface {
	Scan(dest ...any) error
}

func scanNameAuction(row nameAuctionScanner) (domain.NameAuction, error) {
	var auction domain.NameAuction
	var kind string
	var settledAt *time.Time
	if err := row.Scan(&auction.ID, &kind, &auction.Name, &auction.MinBidNanoton, &auction.HighestBid,
		&auction.HighestBidder, &auction.OwnerAddress, &auction.EndsAt, &auction.Settled, &settledAt, &auction.CreatedAt); err != nil {
		return domain.NameAuction{}, err
	}
	auction.Kind = domain.NameAuctionKind(kind)
	if settledAt != nil {
		auction.SettledAt = *settledAt
	}
	return auction, nil
}

func (s *NameAuctionStore) CreateNameAuction(ctx context.Context, req domain.NameAuctionCreateRequest) (domain.NameAuction, error) {
	if s == nil || s.db == nil || req.Name == "" || req.MinBidNanoton < 0 || req.EndsAt.IsZero() {
		return domain.NameAuction{}, domain.ErrNameAuctionInvalid
	}
	var auction domain.NameAuction
	err := withTx(ctx, s.db, "create name auction", func(tx pgx.Tx) error {
		row := tx.QueryRow(ctx, `INSERT INTO name_auctions
(kind,name,min_bid_nanoton,owner_address,ends_at,created_at)
VALUES($1,$2,$3,$4,$5,now()) RETURNING `+nameAuctionColumns,
			string(req.Kind), req.Name, req.MinBidNanoton, req.OwnerAddress, req.EndsAt)
		created, err := scanNameAuction(row)
		if err != nil {
			return err
		}
		auction = created
		return nil
	})
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return domain.NameAuction{}, domain.ErrNameAuctionAlreadyOpen
		}
		return domain.NameAuction{}, fmt.Errorf("create name auction: %w", err)
	}
	return auction, nil
}

func (s *NameAuctionStore) BidNameAuction(ctx context.Context, req domain.NameAuctionBidRequest) (domain.NameAuction, error) {
	if s == nil || s.db == nil || req.AuctionID <= 0 || req.BidderAddress == "" || req.AmountNanoton <= 0 {
		return domain.NameAuction{}, domain.ErrNameAuctionInvalid
	}
	now := req.Date.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	var auction domain.NameAuction
	err := withTx(ctx, s.db, "bid name auction", func(tx pgx.Tx) error {
		current, err := scanNameAuction(tx.QueryRow(ctx, `SELECT `+nameAuctionColumns+` FROM name_auctions WHERE id=$1 FOR UPDATE`, req.AuctionID))
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.ErrNameAuctionNotFound
		}
		if err != nil {
			return err
		}
		if !current.Open(now) {
			return domain.ErrNameAuctionClosed
		}
		if req.AmountNanoton < current.MinBidNanoton || req.AmountNanoton <= current.HighestBid {
			return domain.ErrNameAuctionBidTooLow
		}
		if _, err := tx.Exec(ctx, `UPDATE name_auctions SET highest_bid_nanoton=$2,highest_bidder=$3 WHERE id=$1`,
			req.AuctionID, req.AmountNanoton, req.BidderAddress); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO name_auction_bids(auction_id,bidder_address,amount_nanoton,date)
VALUES($1,$2,$3,$4)`, req.AuctionID, req.BidderAddress, req.AmountNanoton, now); err != nil {
			return err
		}
		current.HighestBid = req.AmountNanoton
		current.HighestBidder = req.BidderAddress
		auction = current
		return nil
	})
	if err != nil {
		return domain.NameAuction{}, err
	}
	return auction, nil
}

func (s *NameAuctionStore) SettleNameAuction(ctx context.Context, req domain.NameAuctionSettleRequest) (domain.NameAuction, error) {
	if s == nil || s.db == nil || req.AuctionID <= 0 {
		return domain.NameAuction{}, domain.ErrNameAuctionInvalid
	}
	now := req.Date.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	var auction domain.NameAuction
	err := withTx(ctx, s.db, "settle name auction", func(tx pgx.Tx) error {
		current, err := scanNameAuction(tx.QueryRow(ctx, `SELECT `+nameAuctionColumns+` FROM name_auctions WHERE id=$1 FOR UPDATE`, req.AuctionID))
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.ErrNameAuctionNotFound
		}
		if err != nil {
			return err
		}
		if current.Settled || now.Before(current.EndsAt) {
			return domain.ErrNameAuctionClosed
		}
		owner := current.OwnerAddress
		if current.HighestBidder != "" {
			owner = current.HighestBidder
		}
		if _, err := tx.Exec(ctx, `UPDATE name_auctions SET settled=true,settled_at=$2,owner_address=$3 WHERE id=$1`,
			req.AuctionID, now, owner); err != nil {
			return err
		}
		current.Settled = true
		current.SettledAt = now
		current.OwnerAddress = owner
		auction = current
		return nil
	})
	if err != nil {
		return domain.NameAuction{}, err
	}
	return auction, nil
}

func (s *NameAuctionStore) NameAuction(ctx context.Context, auctionID int64) (domain.NameAuction, bool, error) {
	if s == nil || s.db == nil {
		return domain.NameAuction{}, false, nil
	}
	auction, err := scanNameAuction(s.db.QueryRow(ctx, `SELECT `+nameAuctionColumns+` FROM name_auctions WHERE id=$1`, auctionID))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.NameAuction{}, false, nil
	}
	if err != nil {
		return domain.NameAuction{}, false, fmt.Errorf("load name auction: %w", err)
	}
	return auction, true, nil
}

func (s *NameAuctionStore) NameAuctionByName(ctx context.Context, name string) (domain.NameAuction, bool, error) {
	if s == nil || s.db == nil || name == "" {
		return domain.NameAuction{}, false, nil
	}
	auction, err := scanNameAuction(s.db.QueryRow(ctx,
		`SELECT `+nameAuctionColumns+` FROM name_auctions WHERE name=$1 ORDER BY settled ASC, id DESC LIMIT 1`, name))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.NameAuction{}, false, nil
	}
	if err != nil {
		return domain.NameAuction{}, false, fmt.Errorf("load name auction by name: %w", err)
	}
	return auction, true, nil
}

func (s *NameAuctionStore) ListNameAuctions(ctx context.Context, kind domain.NameAuctionKind, limit int) ([]domain.NameAuction, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.Query(ctx, `SELECT `+nameAuctionColumns+` FROM name_auctions
WHERE ($1 = '' OR kind = $1) ORDER BY id DESC LIMIT $2`, string(kind), limit)
	if err != nil {
		return nil, fmt.Errorf("list name auctions: %w", err)
	}
	defer rows.Close()
	out := make([]domain.NameAuction, 0)
	for rows.Next() {
		auction, err := scanNameAuction(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, auction)
	}
	return out, rows.Err()
}

func (s *NameAuctionStore) NameAuctionBids(ctx context.Context, auctionID int64, limit int) ([]domain.NameAuctionBid, error) {
	if s == nil || s.db == nil {
		return nil, domain.ErrNameAuctionNotFound
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if _, found, err := s.NameAuction(ctx, auctionID); err != nil {
		return nil, err
	} else if !found {
		return nil, domain.ErrNameAuctionNotFound
	}
	rows, err := s.db.Query(ctx, `SELECT id,auction_id,bidder_address,amount_nanoton,date FROM name_auction_bids
WHERE auction_id=$1 ORDER BY id DESC LIMIT $2`, auctionID, limit)
	if err != nil {
		return nil, fmt.Errorf("list name auction bids: %w", err)
	}
	defer rows.Close()
	out := make([]domain.NameAuctionBid, 0)
	for rows.Next() {
		var bid domain.NameAuctionBid
		if err := rows.Scan(&bid.ID, &bid.AuctionID, &bid.BidderAddress, &bid.AmountNanoton, &bid.Date); err != nil {
			return nil, err
		}
		out = append(out, bid)
	}
	return out, rows.Err()
}
