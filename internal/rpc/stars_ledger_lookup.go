package rpc

import (
	"context"
	"strconv"
	"strings"

	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tlprofile"

	"telesrv/internal/domain"
)

// starsTransactionLookupService is the optional extension of the account Stars
// ledger used by payments.getStarsTransactionsByID and paid-message revenue.
type starsTransactionLookupService interface {
	TransactionsByIDs(ctx context.Context, userID int64, ids []int64) ([]domain.StarsTransaction, error)
	PaidMessagesRevenue(ctx context.Context, ownerUserID, payerUserID int64) (int64, error)
	PaidMessagesChannelRevenue(ctx context.Context, payerUserID, channelID int64) (int64, error)
}

type tonTransactionLookupService interface {
	TonTransactionsByIDs(ctx context.Context, userID int64, ids []int64) ([]domain.TonTransaction, error)
}

type channelStarsTransactionLookupService interface {
	ChannelStarsTransactionsByIDs(ctx context.Context, channelID int64, ids []int64) ([]domain.StarsTransaction, error)
}

type channelTonTransactionLookupService interface {
	ChannelTonTransactionsByIDs(ctx context.Context, channelID int64, ids []int64) ([]domain.TonTransaction, error)
}

type botStarsTransactionLookupService interface {
	BotStarsTransactionsByIDs(ctx context.Context, botUserID int64, ids []int64) ([]domain.StarsTransaction, error)
}

func (r *Router) registerStarsLedgerLookupHandlers(d *tlprofile.Dispatcher) {
	registerRPC[*tg.PaymentsGetStarsTransactionsByIDRequest](d, tlprofile.SemanticMethodPaymentsGetStarsTransactionsByID, func(ctx context.Context, req *tg.PaymentsGetStarsTransactionsByIDRequest) (any, error) {
		return r.onPaymentsGetStarsTransactionsByID(ctx, req)
	})
	registerRPC[*tg.AccountGetPaidMessagesRevenueRequest](d, tlprofile.SemanticMethodAccountGetPaidMessagesRevenue, func(ctx context.Context, req *tg.AccountGetPaidMessagesRevenueRequest) (any, error) {
		return r.onAccountGetPaidMessagesRevenue(ctx, req)
	})
}

func parseStarsTransactionIDs(inputs []tg.InputStarsTransaction) ([]int64, error) {
	if len(inputs) > domain.MaxStarsTransactionsByIDLimit {
		return nil, limitInvalidErr()
	}
	ids := make([]int64, 0, len(inputs))
	seen := make(map[int64]struct{}, len(inputs))
	for _, input := range inputs {
		// Linked refund lookup is not modelled by the local ledger; returning
		// the original row instead would misrepresent the requested transaction.
		if input.Refund || input.GetRefund() {
			return nil, transactionIDInvalidErr()
		}
		raw := strings.TrimSpace(input.ID)
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			return nil, transactionIDInvalidErr()
		}
		if _, duplicate := seen[id]; duplicate {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	return ids, nil
}

func allStarsTransactionsFound(ids []int64, txns []domain.StarsTransaction) bool {
	if len(ids) == 0 {
		return true
	}
	found := make(map[int64]struct{}, len(txns))
	for _, txn := range txns {
		found[txn.ID] = struct{}{}
	}
	for _, id := range ids {
		if _, ok := found[id]; !ok {
			return false
		}
	}
	return true
}

func allTonTransactionsFound(ids []int64, txns []domain.TonTransaction) bool {
	if len(ids) == 0 {
		return true
	}
	found := make(map[int64]struct{}, len(txns))
	for _, txn := range txns {
		found[txn.ID] = struct{}{}
	}
	for _, id := range ids {
		if _, ok := found[id]; !ok {
			return false
		}
	}
	return true
}

func (r *Router) onPaymentsGetStarsTransactionsByID(ctx context.Context, req *tg.PaymentsGetStarsTransactionsByIDRequest) (*tg.PaymentsStarsStatus, error) {
	if req == nil || req.Peer == nil {
		return nil, peerIDInvalidErr()
	}
	ids, err := parseStarsTransactionIDs(req.ID)
	if err != nil {
		return nil, err
	}
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	if status, handled, err := r.botStarsWalletTransactionsByID(ctx, userID, req, ids); handled {
		return status, err
	}
	owner, err := r.checkedDomainPeerFromInputPeer(ctx, userID, req.Peer)
	if err != nil {
		return nil, err
	}
	switch owner.Type {
	case domain.PeerTypeChannel:
		if err := r.checkStarGiftOwnerPermission(ctx, userID, owner); err != nil {
			return nil, err
		}
		return r.channelTransactionsByID(ctx, userID, owner, ids, req.GetTon())
	case domain.PeerTypeUser:
		if owner.ID != userID {
			return nil, peerIDInvalidErr()
		}
		if req.GetTon() {
			return r.userTonTransactionsByID(ctx, userID, ids)
		}
		return r.userStarsTransactionsByID(ctx, userID, ids)
	default:
		return nil, peerIDInvalidErr()
	}
}

func (r *Router) botStarsWalletTransactionsByID(ctx context.Context, userID int64, req *tg.PaymentsGetStarsTransactionsByIDRequest, ids []int64) (*tg.PaymentsStarsStatus, bool, error) {
	botID, _, ok, err := r.botStarsWalletOwner(ctx, userID, req.Peer)
	if err != nil {
		return nil, true, err
	}
	if !ok {
		return nil, false, nil
	}
	if req.GetTon() {
		if len(ids) > 0 {
			// Bot wallets have no TON ledger rows, so requested IDs cannot exist.
			return nil, true, transactionIDInvalidErr()
		}
		return emptyStarsStatus(&tg.StarsTonAmount{}), true, nil
	}
	ledger, supported := r.deps.Gifts.(botStarsWalletReader)
	if !supported {
		if len(ids) > 0 {
			return nil, true, transactionIDInvalidErr()
		}
		return emptyStarsStatus(&tg.StarsAmount{}), true, nil
	}
	balance, err := ledger.BotStarsBalance(ctx, botID)
	if err != nil {
		return nil, true, internalErr()
	}
	out := emptyStarsStatus(&tg.StarsAmount{Amount: balance})
	if len(ids) == 0 {
		return out, true, nil
	}
	lookup, ok := r.deps.Gifts.(botStarsTransactionLookupService)
	if !ok {
		return nil, true, internalErr()
	}
	txns, err := lookup.BotStarsTransactionsByIDs(ctx, botID, ids)
	if err != nil {
		return nil, true, internalErr()
	}
	if !allStarsTransactionsFound(ids, txns) {
		return nil, true, transactionIDInvalidErr()
	}
	if converted := tgStarsTransactions(txns); len(converted) > 0 {
		out.SetHistory(converted)
	}
	if peerIDs := starsTransactionUserIDs(txns); len(peerIDs) > 0 {
		out.Users = tgUsersForViewer(userID, r.domainUsersForIDs(ctx, userID, peerIDs))
	}
	return out, true, nil
}

func (r *Router) userStarsTransactionsByID(ctx context.Context, userID int64, ids []int64) (*tg.PaymentsStarsStatus, error) {
	if r.deps.Stars == nil {
		if len(ids) > 0 {
			return nil, transactionIDInvalidErr()
		}
		return emptyStarsStatus(&tg.StarsAmount{}), nil
	}
	balance, err := r.deps.Stars.GetBalance(ctx, userID)
	if err != nil {
		return nil, starsErr(err)
	}
	out := emptyStarsStatus(&tg.StarsAmount{Amount: balance.Balance})
	if len(ids) == 0 {
		return out, nil
	}
	lookup, ok := r.deps.Stars.(starsTransactionLookupService)
	if !ok {
		return nil, internalErr()
	}
	txns, err := lookup.TransactionsByIDs(ctx, userID, ids)
	if err != nil {
		return nil, starsErr(err)
	}
	if !allStarsTransactionsFound(ids, txns) {
		return nil, transactionIDInvalidErr()
	}
	if converted := tgStarsTransactions(txns); len(converted) > 0 {
		out.SetHistory(converted)
	}
	if peerIDs := starsTransactionUserIDs(txns); len(peerIDs) > 0 {
		out.Users = tgUsersForViewer(userID, r.domainUsersForIDs(ctx, userID, peerIDs))
	}
	return out, nil
}

func (r *Router) userTonTransactionsByID(ctx context.Context, userID int64, ids []int64) (*tg.PaymentsStarsStatus, error) {
	if r.deps.Gifts == nil {
		if len(ids) > 0 {
			return nil, transactionIDInvalidErr()
		}
		return emptyStarsStatus(&tg.StarsTonAmount{}), nil
	}
	balance, err := r.deps.Gifts.TonBalance(ctx, userID)
	if err != nil {
		return nil, internalErr()
	}
	out := emptyStarsStatus(&tg.StarsTonAmount{Amount: balance})
	if len(ids) == 0 {
		return out, nil
	}
	lookup, ok := r.deps.Gifts.(tonTransactionLookupService)
	if !ok {
		return nil, internalErr()
	}
	txns, err := lookup.TonTransactionsByIDs(ctx, userID, ids)
	if err != nil {
		return nil, internalErr()
	}
	if !allTonTransactionsFound(ids, txns) {
		return nil, transactionIDInvalidErr()
	}
	if converted := tgTonTransactions(txns); len(converted) > 0 {
		out.SetHistory(converted)
	}
	if peerIDs := tonTransactionUserIDs(txns); len(peerIDs) > 0 {
		out.Users = tgUsersForViewer(userID, r.domainUsersForIDs(ctx, userID, peerIDs))
	}
	return out, nil
}

func (r *Router) channelTransactionsByID(ctx context.Context, userID int64, owner domain.Peer, ids []int64, ton bool) (*tg.PaymentsStarsStatus, error) {
	ledger, ok := r.deps.Gifts.(channelGiftLedgerReader)
	if !ok {
		if len(ids) > 0 {
			return nil, transactionIDInvalidErr()
		}
		if ton {
			return emptyStarsStatus(&tg.StarsTonAmount{}), nil
		}
		return emptyStarsStatus(&tg.StarsAmount{}), nil
	}
	if ton {
		balance, err := ledger.ChannelTonBalance(ctx, owner.ID)
		if err != nil {
			return nil, internalErr()
		}
		out := emptyStarsStatus(&tg.StarsTonAmount{Amount: balance})
		if len(ids) == 0 {
			return out, nil
		}
		lookup, ok := r.deps.Gifts.(channelTonTransactionLookupService)
		if !ok {
			return nil, internalErr()
		}
		txns, err := lookup.ChannelTonTransactionsByIDs(ctx, owner.ID, ids)
		if err != nil {
			return nil, internalErr()
		}
		if !allTonTransactionsFound(ids, txns) {
			return nil, transactionIDInvalidErr()
		}
		if converted := tgTonTransactions(txns); len(converted) > 0 {
			out.SetHistory(converted)
		}
		r.enrichChannelTonLedgerStatus(ctx, userID, owner.ID, txns, out)
		return out, nil
	}
	balance, err := ledger.ChannelStarsBalance(ctx, owner.ID)
	if err != nil {
		return nil, internalErr()
	}
	out := emptyStarsStatus(&tg.StarsAmount{Amount: balance})
	if len(ids) == 0 {
		return out, nil
	}
	lookup, ok := r.deps.Gifts.(channelStarsTransactionLookupService)
	if !ok {
		return nil, internalErr()
	}
	txns, err := lookup.ChannelStarsTransactionsByIDs(ctx, owner.ID, ids)
	if err != nil {
		return nil, internalErr()
	}
	if !allStarsTransactionsFound(ids, txns) {
		return nil, transactionIDInvalidErr()
	}
	if converted := tgStarsTransactions(txns); len(converted) > 0 {
		out.SetHistory(converted)
	}
	r.enrichChannelStarsLedgerStatus(ctx, userID, owner.ID, txns, out)
	return out, nil
}

func tonTransactionUserIDs(in []domain.TonTransaction) []int64 {
	seen := make(map[int64]struct{}, len(in))
	ids := make([]int64, 0, len(in))
	for _, txn := range in {
		if txn.Peer.Type != domain.PeerTypeUser || txn.Peer.ID == 0 {
			continue
		}
		if _, ok := seen[txn.Peer.ID]; ok {
			continue
		}
		seen[txn.Peer.ID] = struct{}{}
		ids = append(ids, txn.Peer.ID)
	}
	return ids
}

func (r *Router) onAccountGetPaidMessagesRevenue(ctx context.Context, req *tg.AccountGetPaidMessagesRevenueRequest) (*tg.AccountPaidMessagesRevenue, error) {
	if req == nil || req.UserID == nil {
		return nil, inputRequestInvalidErr()
	}
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	payer, found, err := r.userFromInput(ctx, userID, req.UserID)
	if err != nil {
		return nil, internalErr()
	}
	if !found || payer.ID == 0 {
		return nil, userIDInvalidErr()
	}
	if parentInput, ok := req.GetParentPeer(); ok {
		if err := r.validateRequiredSavedHistoryParentPeer(ctx, userID, parentInput); err != nil {
			return nil, err
		}
		parent, _ := r.domainPeerFromInputPeer(userID, parentInput)
		mono, isMono, err := r.resolveMonoforumForAdmin(ctx, userID, parent)
		if err != nil {
			return nil, err
		}
		if !isMono || mono.LinkedMonoforumID == 0 {
			return nil, parentPeerInvalidErr()
		}
		if r.deps.Stars == nil {
			return &tg.AccountPaidMessagesRevenue{}, nil
		}
		ledger, ok := r.deps.Stars.(starsTransactionLookupService)
		if !ok {
			return nil, internalErr()
		}
		revenue, err := ledger.PaidMessagesChannelRevenue(ctx, payer.ID, mono.LinkedMonoforumID)
		if err != nil {
			return nil, internalErr()
		}
		return &tg.AccountPaidMessagesRevenue{StarsAmount: revenue}, nil
	}
	if r.deps.Stars == nil {
		return &tg.AccountPaidMessagesRevenue{}, nil
	}
	ledger, ok := r.deps.Stars.(starsTransactionLookupService)
	if !ok {
		return nil, internalErr()
	}
	revenue, err := ledger.PaidMessagesRevenue(ctx, userID, payer.ID)
	if err != nil {
		return nil, internalErr()
	}
	return &tg.AccountPaidMessagesRevenue{StarsAmount: revenue}, nil
}
