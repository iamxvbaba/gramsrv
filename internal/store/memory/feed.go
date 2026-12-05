package memory

import (
	"context"
	"sync"

	"telesrv/internal/domain"
	"telesrv/internal/store"
)

// FeedStore is the in-memory store.FeedStore used by rpc tests.
type FeedStore struct {
	mu         sync.Mutex
	read       map[feedReadKey]store.FeedReadState
	feedback   map[feedFeedbackKey]store.FeedPostFeedbackKind
	categories map[int64][]int
}

type feedReadKey struct {
	userID   int64
	filterID int
}

type feedFeedbackKey struct {
	userID   int64
	peerType domain.PeerType
	peerID   int64
	msgID    int
}

func NewFeedStore() *FeedStore {
	return &FeedStore{
		read:       make(map[feedReadKey]store.FeedReadState),
		feedback:   make(map[feedFeedbackKey]store.FeedPostFeedbackKind),
		categories: make(map[int64][]int),
	}
}

var _ store.FeedStore = (*FeedStore)(nil)

func (s *FeedStore) GetFeedReadState(_ context.Context, userID int64, filterID int) (store.FeedReadState, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, ok := s.read[feedReadKey{userID: userID, filterID: filterID}]
	if !ok {
		return store.FeedReadState{}, false, nil
	}
	return state, true, nil
}

func (s *FeedStore) SetFeedReadState(_ context.Context, state store.FeedReadState) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.read[feedReadKey{userID: state.UserID, filterID: state.FilterID}] = state
	return nil
}

func (s *FeedStore) GetFeedPostFeedback(_ context.Context, userID int64, peer domain.Peer, msgID int) (store.FeedPostFeedbackKind, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	kind, ok := s.feedback[feedFeedbackKey{userID: userID, peerType: peer.Type, peerID: peer.ID, msgID: msgID}]
	if !ok {
		return "", false, nil
	}
	return kind, true, nil
}

func (s *FeedStore) SetFeedPostFeedback(_ context.Context, userID int64, peer domain.Peer, msgID int, kind store.FeedPostFeedbackKind) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.feedback[feedFeedbackKey{userID: userID, peerType: peer.Type, peerID: peer.ID, msgID: msgID}] = kind
	return nil
}

func (s *FeedStore) GetFeedInterestCategories(_ context.Context, userID int64) ([]int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]int(nil), s.categories[userID]...), nil
}

func (s *FeedStore) SetFeedInterestCategories(_ context.Context, userID int64, ids []int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.categories[userID] = append([]int(nil), ids...)
	return nil
}
