package nameauction

import (
	"context"
	"time"

	"go.uber.org/zap"

	"telesrv/internal/domain"
)

// Reconciler converges live name auctions with the on-chain escrow contract: it
// opens auctions that are not on chain yet, mirrors on-chain bids, and releases
// the escrow of settled auctions. It is a no-op when no contract is configured,
// so it is safe to run unconditionally.
type Reconciler struct {
	svc      *Service
	interval time.Duration
	limit    int
	logger   *zap.Logger
}

// NewReconciler builds the worker. interval <= 0 falls back to a minute and
// limit <= 0 to 100.
func NewReconciler(svc *Service, interval time.Duration, limit int, logger *zap.Logger) *Reconciler {
	if interval <= 0 {
		interval = time.Minute
	}
	if limit <= 0 {
		limit = 100
	}
	if logger == nil {
		logger = zap.NewNop()
	}
	return &Reconciler{svc: svc, interval: interval, limit: limit, logger: logger}
}

// Run drives the periodic reconciliation until ctx is cancelled.
func (r *Reconciler) Run(ctx context.Context) {
	if r == nil || r.svc == nil {
		return
	}
	ticker := time.NewTicker(r.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.RunOnce(ctx)
		}
	}
}

// RunOnce reconciles every auction the store returns for both kinds. It is
// exported so tests can drive one pass deterministically.
func (r *Reconciler) RunOnce(ctx context.Context) {
	if r == nil || r.svc == nil || !r.svc.escrow.Configured() {
		return
	}
	for _, kind := range []domain.NameAuctionKind{domain.NameAuctionKindUsername, domain.NameAuctionKindPhone} {
		auctions, err := r.svc.List(ctx, kind, r.limit)
		if err != nil {
			r.logger.Warn("name auction reconcile: list failed", zap.String("kind", string(kind)), zap.Error(err))
			continue
		}
		for _, auction := range auctions {
			if _, err := r.svc.Reconcile(ctx, auction.ID); err != nil {
				r.logger.Warn("name auction reconcile failed",
					zap.Int64("auction_id", auction.ID), zap.String("name", auction.Name), zap.Error(err))
			}
		}
	}
}
