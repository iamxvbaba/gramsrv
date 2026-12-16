package memory

import (
	"context"
	"errors"
	"sync"

	"telesrv/internal/store"
)

type memoryStatsGraphCacheEntry struct {
	data    string
	expires int
}

// StatsGraphCacheStore is the in-memory implementation of
// store.StatsGraphCacheStore used by RPC tests and local development.
type StatsGraphCacheStore struct {
	mu      sync.RWMutex
	entries map[string]memoryStatsGraphCacheEntry
}

var _ store.StatsGraphCacheStore = (*StatsGraphCacheStore)(nil)

func NewStatsGraphCacheStore() *StatsGraphCacheStore {
	return &StatsGraphCacheStore{entries: make(map[string]memoryStatsGraphCacheEntry)}
}

func (s *StatsGraphCacheStore) GetStatsGraphCache(_ context.Context, key string, now int) (string, bool, error) {
	if s == nil || key == "" {
		return "", false, nil
	}
	s.mu.RLock()
	entry, ok := s.entries[key]
	s.mu.RUnlock()
	if !ok || entry.expires <= now {
		if ok {
			s.mu.Lock()
			if current, exists := s.entries[key]; exists && current.expires <= now {
				delete(s.entries, key)
			}
			s.mu.Unlock()
		}
		return "", false, nil
	}
	return entry.data, true, nil
}

func (s *StatsGraphCacheStore) PutStatsGraphCache(_ context.Context, key, data string, expires int) error {
	if s == nil || key == "" || data == "" {
		return errors.New("invalid stats graph cache entry")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.entries == nil {
		s.entries = make(map[string]memoryStatsGraphCacheEntry)
	}
	s.entries[key] = memoryStatsGraphCacheEntry{data: data, expires: expires}
	return nil
}

func (s *StatsGraphCacheStore) DeleteExpiredStatsGraphCache(_ context.Context, now int, limit int) (int, error) {
	if s == nil || limit <= 0 {
		return 0, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	deleted := 0
	for key, entry := range s.entries {
		if entry.expires > now {
			continue
		}
		delete(s.entries, key)
		deleted++
		if deleted >= limit {
			break
		}
	}
	return deleted, nil
}
