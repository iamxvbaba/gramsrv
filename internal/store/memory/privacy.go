package memory

import (
	"bytes"
	"context"
	"sort"
	"sync"

	"telesrv/internal/domain"
)

type privacyStoreKey struct {
	ownerUserID int64
	key         domain.PrivacyKey
}

// PrivacyStore is an in-memory account privacy rule store for tests/dev mode.
type noPaidMessagesTokenKey struct {
	ownerUserID int64
	tokenHash   [32]byte
}

type PrivacyStore struct {
	mu     sync.RWMutex
	rules  map[privacyStoreKey]domain.PrivacyRules
	tokens map[noPaidMessagesTokenKey]domain.NoPaidMessagesToken
}

func NewPrivacyStore() *PrivacyStore {
	return &PrivacyStore{
		rules:  make(map[privacyStoreKey]domain.PrivacyRules),
		tokens: make(map[noPaidMessagesTokenKey]domain.NoPaidMessagesToken),
	}
}

func (s *PrivacyStore) GetPrivacyRules(_ context.Context, ownerUserID int64, key domain.PrivacyKey) (domain.PrivacyRules, bool, error) {
	s.mu.RLock()
	rules, ok := s.rules[privacyStoreKey{ownerUserID: ownerUserID, key: key}]
	s.mu.RUnlock()
	return clonePrivacyRules(rules), ok, nil
}

func (s *PrivacyStore) SetPrivacyRules(_ context.Context, rules domain.PrivacyRules) error {
	s.mu.Lock()
	s.rules[privacyStoreKey{ownerUserID: rules.OwnerUserID, key: rules.Key}] = clonePrivacyRules(rules)
	s.mu.Unlock()
	return nil
}

func (s *PrivacyStore) MutatePrivacyRules(
	_ context.Context,
	ownerUserID int64,
	key domain.PrivacyKey,
	mutate func(domain.PrivacyRules) (domain.PrivacyRules, bool, error),
) (domain.PrivacyRules, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	storeKey := privacyStoreKey{ownerUserID: ownerUserID, key: key}
	current, ok := s.rules[storeKey]
	if !ok {
		current = domain.PrivacyRules{OwnerUserID: ownerUserID, Key: key}
	}
	current = clonePrivacyRules(current)
	next, changed, err := mutate(current)
	if err != nil {
		return domain.PrivacyRules{}, false, err
	}
	next.OwnerUserID = ownerUserID
	next.Key = key
	if changed {
		s.rules[storeKey] = clonePrivacyRules(next)
	}
	return clonePrivacyRules(next), changed, nil
}

func (s *PrivacyStore) ListPrivacyRules(_ context.Context, ownerUserIDs []int64, keys []domain.PrivacyKey) ([]domain.PrivacyRules, error) {
	if len(ownerUserIDs) == 0 || len(keys) == 0 {
		return nil, nil
	}
	owners := make(map[int64]struct{}, len(ownerUserIDs))
	for _, id := range ownerUserIDs {
		owners[id] = struct{}{}
	}
	keySet := make(map[domain.PrivacyKey]struct{}, len(keys))
	for _, key := range keys {
		keySet[key] = struct{}{}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]domain.PrivacyRules, 0, len(s.rules))
	for k, rules := range s.rules {
		if _, ok := owners[k.ownerUserID]; !ok {
			continue
		}
		if _, ok := keySet[k.key]; !ok {
			continue
		}
		out = append(out, clonePrivacyRules(rules))
	}
	return out, nil
}

func (s *PrivacyStore) SaveNoPaidMessagesToken(_ context.Context, token domain.NoPaidMessagesToken, revokeExisting bool) error {
	if token.OwnerUserID == 0 {
		return domain.ErrNoPaidMessagesTokenInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tokens == nil {
		s.tokens = make(map[noPaidMessagesTokenKey]domain.NoPaidMessagesToken)
	}
	if revokeExisting {
		for key, existing := range s.tokens {
			if key.ownerUserID != token.OwnerUserID {
				continue
			}
			existing.Revoked = true
			s.tokens[key] = existing
		}
	}
	s.tokens[noPaidMessagesTokenKey{ownerUserID: token.OwnerUserID, tokenHash: token.TokenHash}] = token
	keys := make([]noPaidMessagesTokenKey, 0)
	for key := range s.tokens {
		if key.ownerUserID == token.OwnerUserID {
			keys = append(keys, key)
		}
	}
	if len(keys) > domain.MaxNoPaidMessagesTokensPerOwner {
		sort.Slice(keys, func(i, j int) bool {
			left, right := s.tokens[keys[i]], s.tokens[keys[j]]
			if left.CreatedAt != right.CreatedAt {
				return left.CreatedAt > right.CreatedAt
			}
			return bytes.Compare(keys[i].tokenHash[:], keys[j].tokenHash[:]) > 0
		})
		for _, key := range keys[domain.MaxNoPaidMessagesTokensPerOwner:] {
			delete(s.tokens, key)
		}
	}
	return nil
}

func (s *PrivacyStore) GetNoPaidMessagesToken(_ context.Context, ownerUserID int64, tokenHash [32]byte) (domain.NoPaidMessagesToken, bool, error) {
	s.mu.RLock()
	token, ok := s.tokens[noPaidMessagesTokenKey{ownerUserID: ownerUserID, tokenHash: tokenHash}]
	s.mu.RUnlock()
	return token, ok, nil
}

func (s *PrivacyStore) RevokeNoPaidMessagesTokens(_ context.Context, ownerUserID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for key, token := range s.tokens {
		if key.ownerUserID != ownerUserID {
			continue
		}
		token.Revoked = true
		s.tokens[key] = token
	}
	return nil
}

func clonePrivacyRules(in domain.PrivacyRules) domain.PrivacyRules {
	out := in
	out.Rules = make([]domain.PrivacyRule, len(in.Rules))
	for i, rule := range in.Rules {
		out.Rules[i] = rule
		out.Rules[i].UserIDs = append([]int64(nil), rule.UserIDs...)
		out.Rules[i].ChatIDs = append([]int64(nil), rule.ChatIDs...)
	}
	return out
}
