package rpc

import (
	"context"

	"telesrv/internal/domain"
)

// BotAPIStarTransactions pages the authenticated bot's wallet ledger for the
// Bot API getStarTransactions method. The Bot API offset is a row count, so the
// keyset cursor store is walked until the requested window is filled. It reads
// the same bot wallet ledger as getMyStarBalance.
func (r *Router) BotAPIStarTransactions(ctx context.Context, botID int64, offset int64, limit int) ([]domain.StarsTransaction, error) {
	ledger, ok := r.deps.Gifts.(botStarsWalletReader)
	if !ok {
		return nil, internalErr()
	}
	if limit <= 0 {
		limit = 100
	}
	out := make([]domain.StarsTransaction, 0, limit)
	cursor := ""
	toSkip := offset
	for len(out) < limit {
		page, err := ledger.BotStarsTransactions(ctx, botID, domain.StarsTransactionQuery{Offset: cursor, Limit: 100})
		if err != nil {
			return nil, internalErr()
		}
		batch := page.Transactions
		if toSkip > 0 {
			if int64(len(batch)) <= toSkip {
				toSkip -= int64(len(batch))
				batch = nil
			} else {
				batch = batch[toSkip:]
				toSkip = 0
			}
		}
		out = append(out, batch...)
		if page.NextOffset == "" || page.NextOffset == cursor || len(page.Transactions) == 0 {
			break
		}
		cursor = page.NextOffset
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}
