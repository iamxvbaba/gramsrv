package memory

import (
	"context"
	"sync"

	"telesrv/internal/domain"
	"telesrv/internal/store"
)

// PeerSpamStore is the in-memory store.PeerSpamStore used by rpc tests.
type PeerSpamStore struct {
	mu    sync.RWMutex
	marks map[peerSpamKey]struct{}
}

type peerSpamKey struct {
	userID int64
	peer   domain.Peer
}

var _ store.PeerSpamStore = (*PeerSpamStore)(nil)

func NewPeerSpamStore() *PeerSpamStore {
	return &PeerSpamStore{marks: make(map[peerSpamKey]struct{})}
}

func (s *PeerSpamStore) SetPeerSpam(_ context.Context, userID int64, peer domain.Peer, spam bool) error {
	if userID == 0 || peer.Type == "" || peer.ID == 0 {
		return domain.ErrPeerSpamInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	key := peerSpamKey{userID: userID, peer: peer}
	if spam {
		s.marks[key] = struct{}{}
	} else {
		delete(s.marks, key)
	}
	return nil
}

func (s *PeerSpamStore) PeerSpamFor(_ context.Context, userID int64, peers []domain.Peer) (map[domain.Peer]bool, error) {
	if userID == 0 {
		return nil, domain.ErrPeerSpamInvalid
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[domain.Peer]bool)
	for _, peer := range peers {
		if peer.Type == "" || peer.ID == 0 {
			continue
		}
		if _, ok := s.marks[peerSpamKey{userID: userID, peer: peer}]; ok {
			out[peer] = true
		}
	}
	return out, nil
}
