package memory

import (
	"context"
	"sync"

	"telesrv/internal/domain"
	"telesrv/internal/store"
)

// SIMBindStore is the in-memory store.SIMBindStore used by rpc tests.
type SIMBindStore struct {
	mu         sync.Mutex
	states     map[int64]domain.SIMBindState
	challenges map[simBindChallengeKey]domain.SIMBindChallenge
}

type simBindChallengeKey struct {
	userID int64
	kind   store.SIMBindChallengeKind
}

func NewSIMBindStore() *SIMBindStore {
	return &SIMBindStore{
		states:     make(map[int64]domain.SIMBindState),
		challenges: make(map[simBindChallengeKey]domain.SIMBindChallenge),
	}
}

var _ store.SIMBindStore = (*SIMBindStore)(nil)

func (s *SIMBindStore) GetSIMBindState(_ context.Context, userID int64) (domain.SIMBindState, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, ok := s.states[userID]
	if !ok {
		return domain.SIMBindState{}, false, nil
	}
	return state, true, nil
}

func (s *SIMBindStore) SetSIMBindState(_ context.Context, state domain.SIMBindState) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.states[state.UserID] = state
	return nil
}

func (s *SIMBindStore) GetSIMBindChallenge(_ context.Context, userID int64, match store.SIMBindChallengeMatch) (domain.SIMBindChallenge, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	challenge, ok := s.challenges[simBindChallengeKey{userID: userID, kind: match.Kind()}]
	if !ok {
		return domain.SIMBindChallenge{}, false, nil
	}
	return challenge, true, nil
}

func (s *SIMBindStore) SetSIMBindChallenge(_ context.Context, challenge domain.SIMBindChallenge) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.challenges[simBindChallengeKey{userID: challenge.UserID, kind: store.KindOfChallenge(challenge)}] = challenge
	return nil
}

func (s *SIMBindStore) IncrementSIMBindChallengeAttempts(_ context.Context, userID int64, match store.SIMBindChallengeMatch, value string) (int, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := simBindChallengeKey{userID: userID, kind: match.Kind()}
	challenge, ok := s.challenges[key]
	if !ok || !matchSIMBindChallenge(challenge, match, value) {
		return 0, false, nil
	}
	challenge.Attempts++
	s.challenges[key] = challenge
	return challenge.Attempts, true, nil
}

func (s *SIMBindStore) ConsumeSIMBindChallenge(_ context.Context, userID int64, match store.SIMBindChallengeMatch, value string) (domain.SIMBindChallenge, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := simBindChallengeKey{userID: userID, kind: match.Kind()}
	challenge, ok := s.challenges[key]
	if !ok || !matchSIMBindChallenge(challenge, match, value) {
		return domain.SIMBindChallenge{}, false, nil
	}
	delete(s.challenges, key)
	return challenge, true, nil
}

func matchSIMBindChallenge(challenge domain.SIMBindChallenge, match store.SIMBindChallengeMatch, value string) bool {
	switch match {
	case store.SIMBindMatchPhoneCodeHash:
		return challenge.PhoneCodeHash != "" && challenge.PhoneCodeHash == value
	case store.SIMBindMatchToken, store.SIMBindMatchNonce:
		return challenge.Token != "" && challenge.Token == value
	default:
		return false
	}
}

func (s *SIMBindStore) MarkSIMBindWeak(_ context.Context, userID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, ok := s.states[userID]
	if !ok || !state.Bound {
		return nil
	}
	state.Weak = true
	s.states[userID] = state
	return nil
}

func (s *SIMBindStore) MarkSIMBindBound(_ context.Context, userID int64, primary bool, primaryAuthKey string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	state := s.states[userID]
	state.UserID = userID
	state.Bound = true
	// A verified bind re-establishes trust after a reported SIM change.
	state.Weak = false
	// Only the primary bind records the binding session, so a non-primary outbound
	// confirm cannot overwrite the recorded primary auth key.
	if primary {
		state.Primary = true
		if primaryAuthKey != "" {
			state.PrimaryAuthKey = primaryAuthKey
		}
	}
	s.states[userID] = state
	return nil
}

func (s *SIMBindStore) UpdateSIMBindStatus(_ context.Context, userID int64, limited bool, prompt string, nextCheck int, lastSeq int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	state := s.states[userID]
	state.UserID = userID
	state.Limited = limited
	state.Prompt = prompt
	state.NextCheck = nextCheck
	state.LastSeq = lastSeq
	s.states[userID] = state
	return nil
}

func (s *SIMBindStore) DeleteSIMBindChallenge(_ context.Context, userID int64, match store.SIMBindChallengeMatch, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := simBindChallengeKey{userID: userID, kind: match.Kind()}
	challenge, ok := s.challenges[key]
	if !ok || !matchSIMBindChallenge(challenge, match, value) {
		return nil
	}
	delete(s.challenges, key)
	return nil
}

func (s *SIMBindStore) RestoreSIMBindChallenge(_ context.Context, challenge domain.SIMBindChallenge) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := simBindChallengeKey{userID: challenge.UserID, kind: store.KindOfChallenge(challenge)}
	if _, exists := s.challenges[key]; exists {
		return nil
	}
	s.challenges[key] = challenge
	return nil
}
