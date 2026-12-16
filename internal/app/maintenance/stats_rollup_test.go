package maintenance

import (
	"context"
	"testing"
	"time"

	"go.uber.org/zap"

	"telesrv/internal/domain"
)

type fakeStatsRollupStore struct {
	channels    []int64
	listAfters  []int64
	listLimits  []int
	refreshReqs []domain.ChannelStatsRollupRefreshRequest
}

func (f *fakeStatsRollupStore) ListChannelStatsRollupChannelIDs(_ context.Context, afterID int64, limit int) ([]int64, error) {
	f.listAfters = append(f.listAfters, afterID)
	f.listLimits = append(f.listLimits, limit)
	out := make([]int64, 0, limit)
	for _, id := range f.channels {
		if id <= afterID {
			continue
		}
		out = append(out, id)
		if len(out) == limit {
			break
		}
	}
	return out, nil
}

func (f *fakeStatsRollupStore) RefreshChannelStatsRollups(_ context.Context, req domain.ChannelStatsRollupRefreshRequest) (domain.ChannelStatsRollupRefreshResult, error) {
	f.refreshReqs = append(f.refreshReqs, req)
	return domain.ChannelStatsRollupRefreshResult{Acquired: true, DaysWritten: 1}, nil
}

func TestStatsRollupWorkerRefreshesRecentCompleteDaysAndAdvancesCursor(t *testing.T) {
	store := &fakeStatsRollupStore{channels: []int64{101, 102}}
	w := NewStatsRollupWorker(store, "worker-1", zap.NewNop(), time.Hour, 2, 1, 77)
	now := time.Now().Unix()
	currentDay := now - now%86400
	ctx := context.Background()

	w.runOnce(ctx)
	if len(store.listAfters) != 1 || store.listAfters[0] != 0 || store.listLimits[0] != 1 {
		t.Fatalf("first list = after %v limit %v, want [0]/[1]", store.listAfters, store.listLimits)
	}
	if len(store.refreshReqs) != 2 {
		t.Fatalf("first refresh calls = %d, want 2 days for channel 101", len(store.refreshReqs))
	}
	for i, req := range store.refreshReqs {
		if req.ChannelID != 101 || req.Owner != "worker-1" || req.LeaseTTL != 77 || req.Now != int(now) {
			t.Fatalf("refresh[%d] = %+v", i, req)
		}
		wantDay := int(currentDay - int64(i+1)*86400)
		if req.Period.MinDate != wantDay || req.Period.MaxDate != wantDay+86400 {
			t.Fatalf("refresh[%d] period = %+v, want day %d", i, req.Period, wantDay)
		}
	}
	if w.cursor != 101 {
		t.Fatalf("cursor after full page = %d, want 101", w.cursor)
	}
	store.refreshReqs = nil
	w.runOnce(ctx)
	if len(store.listAfters) != 2 || store.listAfters[1] != 101 {
		t.Fatalf("second list afters = %v, want second after 101", store.listAfters)
	}
	if len(store.refreshReqs) != 2 || store.refreshReqs[0].ChannelID != 102 {
		t.Fatalf("second refresh calls = %+v, want channel 102", store.refreshReqs)
	}
	if w.cursor != 102 {
		t.Fatalf("cursor after second full page = %d, want 102", w.cursor)
	}
	store.refreshReqs = nil
	w.runOnce(ctx)
	if len(store.listAfters) != 3 || store.listAfters[2] != 102 {
		t.Fatalf("third list afters = %v, want third after 102", store.listAfters)
	}
	if len(store.refreshReqs) != 0 {
		t.Fatalf("third refresh calls = %d, want 0", len(store.refreshReqs))
	}
	if w.cursor != 0 {
		t.Fatalf("cursor after short page = %d, want reset to 0", w.cursor)
	}
}
