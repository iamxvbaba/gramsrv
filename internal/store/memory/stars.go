package memory

import (
	"context"
	"sync"

	"telesrv/internal/domain"
)

// StarsStore is the in-memory implementation of store.StarsStore, replicating the postgres
// version's atomic semantics (read-check-write under a single mutex, equivalent to SELECT ... FOR UPDATE).
type StarsStore struct {
	mu     sync.Mutex
	states map[int64]*starsState
	nextID int64
}

type starsState struct {
	balance int64
	granted bool
	txns    []domain.StarsTransaction // append order, reversed on read
}

// NewStarsStore creates an in-memory StarsStore.
func NewStarsStore() *StarsStore {
	return &StarsStore{states: make(map[int64]*starsState)}
}

func (s *StarsStore) GetBalance(_ context.Context, userID int64) (domain.StarsBalance, error) {
	if userID == 0 {
		return domain.StarsBalance{}, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.states[userID]
	if st == nil {
		return domain.StarsBalance{UserID: userID}, nil
	}
	return domain.StarsBalance{UserID: userID, Balance: st.balance, Granted: st.granted}, nil
}

func (s *StarsStore) EnsureGrant(_ context.Context, userID, amount int64, date int) (domain.StarsBalance, bool, error) {
	if userID == 0 {
		return domain.StarsBalance{}, false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.states[userID]
	if st == nil {
		st = &starsState{}
		s.states[userID] = st
	}
	if amount <= 0 {
		return domain.StarsBalance{UserID: userID, Balance: st.balance, Granted: st.granted}, false, nil
	}
	if st.granted {
		return domain.StarsBalance{UserID: userID, Balance: st.balance, Granted: true}, false, nil
	}
	st.balance += amount
	st.granted = true
	s.appendTxn(st, userID, amount, domain.StarsReasonGrant, domain.Peer{}, date, "", "")
	return domain.StarsBalance{UserID: userID, Balance: st.balance, Granted: true}, true, nil
}

func (s *StarsStore) Credit(_ context.Context, userID, amount int64, reason domain.StarsTransactionReason, peer domain.Peer, date int, title, desc string) (domain.StarsBalance, error) {
	if userID == 0 || amount <= 0 {
		return domain.StarsBalance{}, domain.ErrStarsInvalidAmount
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.states[userID]
	if st == nil {
		st = &starsState{}
		s.states[userID] = st
	}
	st.balance += amount
	s.appendTxn(st, userID, amount, reason, peer, date, title, desc)
	return domain.StarsBalance{UserID: userID, Balance: st.balance, Granted: st.granted}, nil
}

func (s *StarsStore) Debit(_ context.Context, userID, amount int64, reason domain.StarsTransactionReason, peer domain.Peer, date int, title, desc string) (domain.StarsBalance, error) {
	if userID == 0 || amount <= 0 {
		return domain.StarsBalance{}, domain.ErrStarsInvalidAmount
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.states[userID]
	if st == nil || st.balance < amount {
		return domain.StarsBalance{}, domain.ErrStarsInsufficient
	}
	st.balance -= amount
	s.appendTxn(st, userID, -amount, reason, peer, date, title, desc)
	return domain.StarsBalance{UserID: userID, Balance: st.balance, Granted: st.granted}, nil
}

func (s *StarsStore) ListTransactions(_ context.Context, userID int64, query domain.StarsTransactionQuery) (domain.StarsTransactionPage, error) {
	if userID == 0 {
		return domain.StarsTransactionPage{}, nil
	}
	query, err := domain.NormalizeStarsTransactionQuery(query)
	if err != nil {
		return domain.StarsTransactionPage{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.states[userID]
	if st == nil {
		return domain.StarsTransactionPage{}, nil
	}
	page := domain.StarsTransactionPage{Balance: st.balance}
	cursor, hasCursor := domain.DecodeStarsCursor(query.Offset)
	out := make([]domain.StarsTransaction, 0, query.Limit+1)
	appendMatch := func(t domain.StarsTransaction) bool {
		if hasCursor {
			if query.Ascending && t.ID <= cursor {
				return false
			}
			if !query.Ascending && t.ID >= cursor {
				return false
			}
		}
		if !query.Direction.IncludesAmount(t.Amount) {
			return false
		}
		out = append(out, t)
		return len(out) > query.Limit
	}
	if query.Ascending {
		for i := 0; i < len(st.txns) && len(out) <= query.Limit; i++ {
			appendMatch(st.txns[i])
		}
	} else {
		for i := len(st.txns) - 1; i >= 0 && len(out) <= query.Limit; i-- {
			appendMatch(st.txns[i])
		}
	}
	if len(out) > query.Limit {
		out = out[:query.Limit]
		page.NextOffset = domain.EncodeStarsCursor(out[len(out)-1].ID)
	}
	page.Transactions = out
	return page, nil
}

func (s *StarsStore) TransactionsByIDs(_ context.Context, userID int64, ids []int64) ([]domain.StarsTransaction, error) {
	if userID == 0 || len(ids) == 0 {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.states[userID]
	if st == nil {
		return nil, nil
	}
	byID := make(map[int64]domain.StarsTransaction, len(st.txns))
	for _, txn := range st.txns {
		byID[txn.ID] = txn
	}
	out := make([]domain.StarsTransaction, 0, len(ids))
	seen := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, duplicate := seen[id]; duplicate {
			continue
		}
		seen[id] = struct{}{}
		if txn, ok := byID[id]; ok {
			out = append(out, txn)
		}
	}
	return out, nil
}

func (s *StarsStore) PaidMessagesRevenue(_ context.Context, ownerUserID, payerUserID int64) (int64, error) {
	if ownerUserID <= 0 || payerUserID <= 0 {
		return 0, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.states[ownerUserID]
	if st == nil {
		return 0, nil
	}
	var total int64
	for _, txn := range st.txns {
		if txn.Reason != domain.StarsReasonPaidMessage || txn.Amount <= 0 ||
			txn.Peer.Type != domain.PeerTypeUser || txn.Peer.ID != payerUserID {
			continue
		}
		total += txn.Amount
	}
	return total, nil
}

func (s *StarsStore) PaidMessagesChannelRevenue(_ context.Context, payerUserID, channelID int64) (int64, error) {
	if payerUserID <= 0 || channelID <= 0 {
		return 0, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.states[payerUserID]
	if st == nil {
		return 0, nil
	}
	var total int64
	for _, txn := range st.txns {
		if txn.Reason != domain.StarsReasonPaidMessage || txn.Amount >= 0 ||
			txn.Peer.Type != domain.PeerTypeChannel || txn.Peer.ID != channelID {
			continue
		}
		total += (-txn.Amount * domain.PaidMessagesChannelCommissionPermille) / 1000
	}
	return total, nil
}

// ChargePrivatePaidMessage debits the sender, credits the recipient creator
// share, and appends both paid_message ledger rows under one lock, matching
// chargePaidMessageStarsTx in the PostgreSQL store.
func (s *StarsStore) ChargePrivatePaidMessage(_ context.Context, senderUserID, recipientUserID, amount int64, date int) (*domain.PaidStarsCharge, error) {
	if senderUserID == 0 || recipientUserID == 0 || senderUserID == recipientUserID || amount <= 0 {
		return nil, domain.ErrStarsInvalidAmount
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sender := s.states[senderUserID]
	if sender == nil || sender.balance < amount {
		return nil, domain.ErrStarsInsufficient
	}
	sender.balance -= amount
	s.appendTxn(sender, senderUserID, -amount, domain.StarsReasonPaidMessage,
		domain.Peer{Type: domain.PeerTypeUser, ID: recipientUserID}, date, "Paid message", "")
	credited := amount * domain.PaidMessagesChannelCommissionPermille / 1000
	recipient := s.states[recipientUserID]
	if recipient == nil {
		recipient = &starsState{}
		s.states[recipientUserID] = recipient
	}
	recipient.balance += credited
	if credited > 0 {
		s.appendTxn(recipient, recipientUserID, credited, domain.StarsReasonPaidMessage,
			domain.Peer{Type: domain.PeerTypeUser, ID: senderUserID}, date, "Paid message", "")
	}
	return &domain.PaidStarsCharge{
		Amount:           amount,
		SenderBalance:    sender.balance,
		RecipientBalance: recipient.balance,
	}, nil
}

// ChargeChannelPaidMessage debits the sender for a paid monoforum message
// against the parent broadcast channel. The channel balance itself lives in
// ChannelStore.channelStarsBalances; this method records the debit ledger row
// that PaidMessagesChannelRevenue derives the creator share from.
func (s *StarsStore) ChargeChannelPaidMessage(_ context.Context, senderUserID, channelID, amount int64, date int) (domain.StarsBalance, error) {
	if senderUserID == 0 || channelID == 0 || amount <= 0 {
		return domain.StarsBalance{}, domain.ErrStarsInvalidAmount
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sender := s.states[senderUserID]
	if sender == nil || sender.balance < amount {
		return domain.StarsBalance{}, domain.ErrStarsInsufficient
	}
	sender.balance -= amount
	s.appendTxn(sender, senderUserID, -amount, domain.StarsReasonPaidMessage,
		domain.Peer{Type: domain.PeerTypeChannel, ID: channelID}, date, "Paid message", "")
	return domain.StarsBalance{UserID: senderUserID, Balance: sender.balance, Granted: sender.granted}, nil
}

func (s *StarsStore) appendTxn(st *starsState, userID, amount int64, reason domain.StarsTransactionReason, peer domain.Peer, date int, title, desc string) {
	s.nextID++
	st.txns = append(st.txns, domain.StarsTransaction{
		ID:          s.nextID,
		UserID:      userID,
		Peer:        peer,
		Amount:      amount,
		Date:        date,
		Reason:      reason,
		Title:       title,
		Description: desc,
	})
}
