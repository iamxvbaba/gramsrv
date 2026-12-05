package memory

import (
	"context"
	"errors"
	"sort"
	"sync"

	"telesrv/internal/domain"
	"telesrv/internal/store"
)

// PaymentIntentStore is the in-memory implementation of
// store.PaymentIntentStore. It mirrors the postgres version: all transitions
// happen under one mutex, so a replayed callback is a no-op.
type PaymentIntentStore struct {
	mu         sync.Mutex
	byToken    map[string]domain.PaymentIntent
	byProvider map[string]string // "provider\x00id" -> token
}

// NewPaymentIntentStore creates an in-memory PaymentIntentStore.
func NewPaymentIntentStore() *PaymentIntentStore {
	return &PaymentIntentStore{
		byToken:    make(map[string]domain.PaymentIntent),
		byProvider: make(map[string]string),
	}
}

func paymentProviderKey(provider, id string) string { return provider + "\x00" + id }

func (s *PaymentIntentStore) CreatePaymentIntent(_ context.Context, intent domain.PaymentIntent) (domain.PaymentIntent, error) {
	if intent.Token == "" {
		return domain.PaymentIntent{}, errors.New("payment intent token is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.byToken[intent.Token]; ok {
		return domain.PaymentIntent{}, store.ErrPaymentIntentExists
	}
	s.byToken[intent.Token] = intent
	return intent, nil
}

func (s *PaymentIntentStore) AttachPaymentIntentProvider(_ context.Context, token, provider, providerPaymentID, payURL, qrPayload string, expiresAt int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	intent, ok := s.byToken[token]
	if !ok {
		return errors.New("payment intent not found")
	}
	if intent.Status != domain.PaymentIntentPending {
		return errors.New("payment intent is no longer pending")
	}
	intent.Provider = provider
	intent.ProviderPaymentID = providerPaymentID
	intent.PayURL = payURL
	intent.QRPayload = qrPayload
	if expiresAt > intent.ExpiresAt {
		intent.ExpiresAt = expiresAt
	}
	s.byToken[token] = intent
	if providerPaymentID != "" {
		s.byProvider[paymentProviderKey(provider, providerPaymentID)] = token
	}
	return nil
}

func (s *PaymentIntentStore) PaymentIntentByToken(_ context.Context, token string) (domain.PaymentIntent, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	intent, ok := s.byToken[token]
	return intent, ok, nil
}

func (s *PaymentIntentStore) PaymentIntentByProvider(_ context.Context, provider, providerPaymentID string) (domain.PaymentIntent, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	token, ok := s.byProvider[paymentProviderKey(provider, providerPaymentID)]
	if !ok {
		return domain.PaymentIntent{}, false, nil
	}
	intent, ok := s.byToken[token]
	return intent, ok, nil
}

func (s *PaymentIntentStore) MarkPaymentIntentPaid(_ context.Context, provider, providerPaymentID string, paidAt int) (domain.PaymentIntent, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	token, ok := s.byProvider[paymentProviderKey(provider, providerPaymentID)]
	if !ok {
		return domain.PaymentIntent{}, false, nil
	}
	intent := s.byToken[token]
	// Match Postgres: a pending or expired intent transitions to paid (a late
	// callback after our TTL must still settle).
	if intent.Status != domain.PaymentIntentPending && intent.Status != domain.PaymentIntentExpired {
		return intent, false, nil
	}
	intent.Status = domain.PaymentIntentPaid
	intent.PaidAt = paidAt
	s.byToken[token] = intent
	return intent, true, nil
}

func (s *PaymentIntentStore) MarkPaymentIntentStatus(_ context.Context, token string, status domain.PaymentIntentStatus) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	intent, ok := s.byToken[token]
	if !ok {
		return errors.New("payment intent not found")
	}
	if intent.Status == domain.PaymentIntentPaid {
		return nil
	}
	intent.Status = status
	s.byToken[token] = intent
	return nil
}

func (s *PaymentIntentStore) MarkPaymentIntentSettled(_ context.Context, token string, settledAt int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	intent, ok := s.byToken[token]
	if !ok {
		return errors.New("payment intent not found")
	}
	if intent.Status == domain.PaymentIntentPaid && intent.SettledAt == 0 {
		intent.SettledAt = settledAt
		s.byToken[token] = intent
	}
	return nil
}

func (s *PaymentIntentStore) RecordPaymentIntentSettleFailure(_ context.Context, token string, maxAttempts int) error {
	if maxAttempts <= 0 {
		maxAttempts = 1
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	intent, ok := s.byToken[token]
	if !ok {
		return errors.New("payment intent not found")
	}
	if intent.Status != domain.PaymentIntentPaid || intent.SettledAt != 0 {
		return nil
	}
	intent.SettleAttempts++
	if intent.SettleAttempts >= maxAttempts {
		intent.NeedsAttention = true
	}
	s.byToken[token] = intent
	return nil
}

func (s *PaymentIntentStore) ExpirePendingPaymentIntents(_ context.Context, now, limit int) (int, error) {
	if limit <= 0 {
		limit = 500
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	changed := 0
	for token, intent := range s.byToken {
		if changed >= limit {
			break
		}
		if intent.Status == domain.PaymentIntentPending && intent.ExpiresAt > 0 && intent.ExpiresAt <= now {
			intent.Status = domain.PaymentIntentExpired
			s.byToken[token] = intent
			changed++
		}
	}
	return changed, nil
}

func (s *PaymentIntentStore) DeleteTerminalPaymentIntents(_ context.Context, before, limit int) (int, error) {
	if limit <= 0 {
		limit = 500
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	deleted := 0
	for token, intent := range s.byToken {
		if deleted >= limit {
			break
		}
		// Settled (paid) rows are kept as the audit trail.
		terminal := intent.Status == domain.PaymentIntentExpired || intent.Status == domain.PaymentIntentFailed
		if terminal && intent.CreatedAt < before {
			delete(s.byToken, token)
			delete(s.byProvider, paymentProviderKey(intent.Provider, intent.ProviderPaymentID))
			deleted++
		}
	}
	return deleted, nil
}

func (s *PaymentIntentStore) ResetPaymentIntentAttention(_ context.Context, token string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	intent, ok := s.byToken[token]
	if !ok {
		return false, nil
	}
	if intent.Status != domain.PaymentIntentPaid || intent.SettledAt != 0 || !intent.NeedsAttention {
		return false, nil
	}
	intent.NeedsAttention = false
	intent.SettleAttempts = 0
	s.byToken[token] = intent
	return true, nil
}

func (s *PaymentIntentStore) PaidUnsettledPaymentIntents(_ context.Context, limit int) ([]domain.PaymentIntent, error) {
	if limit <= 0 {
		limit = 100
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]domain.PaymentIntent, 0)
	for _, intent := range s.byToken {
		if intent.Status == domain.PaymentIntentPaid && intent.SettledAt == 0 && !intent.NeedsAttention {
			out = append(out, intent)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].PaidAt != out[j].PaidAt {
			return out[i].PaidAt < out[j].PaidAt
		}
		return out[i].Token < out[j].Token
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (s *PaymentIntentStore) ListPaymentIntents(_ context.Context, limit int) ([]domain.PaymentIntent, error) {
	if limit <= 0 {
		limit = 100
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]domain.PaymentIntent, 0, len(s.byToken))
	for _, intent := range s.byToken {
		out = append(out, intent)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt > out[j].CreatedAt
		}
		return out[i].Token < out[j].Token
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}
