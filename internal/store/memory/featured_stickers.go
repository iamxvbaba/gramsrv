package memory

import (
	"context"
	"sort"
	"sync"

	"telesrv/internal/store"
)

// FeaturedStickerReadStore is the in-memory store.FeaturedStickerReadStore used by tests.
type FeaturedStickerReadStore struct {
	mu    sync.Mutex
	seq   int64
	reads map[int64]map[int64]int64
}

func NewFeaturedStickerReadStore() *FeaturedStickerReadStore {
	return &FeaturedStickerReadStore{reads: make(map[int64]map[int64]int64)}
}

var _ store.FeaturedStickerReadStore = (*FeaturedStickerReadStore)(nil)

func (s *FeaturedStickerReadStore) ListFeaturedStickerReadIDs(_ context.Context, userID int64, limit int) ([]int64, error) {
	if s == nil || userID <= 0 {
		return nil, nil
	}
	if limit <= 0 || limit > store.MaxFeaturedStickerReadIDsPerUser {
		limit = store.MaxFeaturedStickerReadIDsPerUser
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	read := s.reads[userID]
	if len(read) == 0 {
		return nil, nil
	}
	type item struct {
		id  int64
		seq int64
	}
	items := make([]item, 0, len(read))
	for id, seq := range read {
		items = append(items, item{id: id, seq: seq})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].seq != items[j].seq {
			return items[i].seq > items[j].seq
		}
		return items[i].id > items[j].id
	})
	if len(items) > limit {
		items = items[:limit]
	}
	out := make([]int64, 0, len(items))
	for _, it := range items {
		out = append(out, it.id)
	}
	return out, nil
}

func (s *FeaturedStickerReadStore) MarkFeaturedStickersRead(_ context.Context, userID int64, setIDs []int64) error {
	if s == nil || userID <= 0 || len(setIDs) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	read := s.reads[userID]
	if read == nil {
		read = make(map[int64]int64)
		s.reads[userID] = read
	}
	for _, id := range setIDs {
		if id <= 0 {
			continue
		}
		s.seq++
		read[id] = s.seq
	}
	for len(read) > store.MaxFeaturedStickerReadIDsPerUser {
		oldestID := int64(0)
		oldestSeq := int64(0)
		first := true
		for id, seq := range read {
			if first || seq < oldestSeq || (seq == oldestSeq && id < oldestID) {
				oldestID, oldestSeq, first = id, seq, false
			}
		}
		delete(read, oldestID)
	}
	return nil
}
