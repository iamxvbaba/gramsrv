package memory

import (
	"context"
	"sync"
	"time"

	"telesrv/internal/domain"
)

// TmpPasswordStore is the in-memory store.TmpPasswordStore. It has no foreign
// key to authorizations, so a deleted authorization leaves its grant behind;
// the account service rejects such a grant through its authorization binding.
type TmpPasswordStore struct {
	mu     sync.RWMutex
	grants map[[8]byte]domain.TmpPasswordGrant
}

func NewTmpPasswordStore() *TmpPasswordStore {
	return &TmpPasswordStore{grants: make(map[[8]byte]domain.TmpPasswordGrant)}
}

func (s *TmpPasswordStore) PutTmpPassword(_ context.Context, grant domain.TmpPasswordGrant) error {
	s.mu.Lock()
	s.grants[grant.AuthKeyID] = grant
	s.mu.Unlock()
	return nil
}

func (s *TmpPasswordStore) TmpPasswordByAuthKey(_ context.Context, authKeyID [8]byte) (domain.TmpPasswordGrant, bool, error) {
	s.mu.RLock()
	grant, found := s.grants[authKeyID]
	s.mu.RUnlock()
	return grant, found, nil
}

// DeleteTmpPassword consumes the grant under the write lock, so only one of two
// concurrent proofs can match.
func (s *TmpPasswordStore) DeleteTmpPassword(_ context.Context, authKeyID [8]byte, userID int64, secretHash [32]byte, now time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	grant, found := s.grants[authKeyID]
	if !found || grant.UserID != userID || grant.SecretHash != secretHash || now.Unix() >= grant.ValidUntil.Unix() {
		return false, nil
	}
	delete(s.grants, authKeyID)
	return true, nil
}
