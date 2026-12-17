package memory

import (
	"context"
	"fmt"
	"sort"
	"time"

	"telesrv/internal/domain"
	"telesrv/internal/store"
)

var (
	_ store.ChannelStatsRollupStore          = (*ChannelStore)(nil)
	_ store.ChannelStatsRollupRetentionStore = (*ChannelStore)(nil)
)

// RefreshChannelStatsRollups materializes complete UTC-day snapshots for one
// channel under an in-memory lease mirroring the PostgreSQL implementation.
func (s *ChannelStore) RefreshChannelStatsRollups(ctx context.Context, req domain.ChannelStatsRollupRefreshRequest) (domain.ChannelStatsRollupRefreshResult, error) {
	if req.ChannelID == 0 || !req.Period.Valid() || req.Period.MinDate%86400 != 0 || req.Period.MaxDate%86400 != 0 ||
		req.Owner == "" || req.LeaseTTL <= 0 {
		return domain.ChannelStatsRollupRefreshResult{}, domain.ErrChannelInvalid
	}
	now := req.Now
	if now <= 0 {
		now = int(time.Now().Unix())
	}
	key := fmt.Sprintf("stats_rollup:%d:%d:%d", req.ChannelID, req.Period.MinDate, req.Period.MaxDate)
	s.mu.Lock()
	// Validate the channel before acquiring the lease so invalid/deleted channel
	// ids never accumulate leases, matching the role-free PostgreSQL worker path.
	channel, exists := s.channels[req.ChannelID]
	if exists && channel.Deleted {
		exists = false
	}
	if !exists {
		s.mu.Unlock()
		return domain.ChannelStatsRollupRefreshResult{}, domain.ErrChannelInvalid
	}
	if existing, ok := s.statsRollupLeases[key]; ok && existing.expires > now {
		s.mu.Unlock()
		return domain.ChannelStatsRollupRefreshResult{Acquired: false}, nil
	}
	s.statsRollupLeases[key] = memoryStatsRollupLease{owner: req.Owner, expires: now + req.LeaseTTL}
	s.mu.Unlock()
	// Retain the lease until its TTL expiry on success to avoid recomputing the
	// same day on every worker tick; retention reclaims expired leases bounded
	// by batch. Errors release the lease immediately.
	completed := false
	defer func() {
		if completed {
			return
		}
		s.mu.Lock()
		if lease, ok := s.statsRollupLeases[key]; ok && lease.owner == req.Owner {
			delete(s.statsRollupLeases, key)
		}
		s.mu.Unlock()
	}()
	started := time.Now()
	written := 0
	for dayStart := req.Period.MinDate; dayStart < req.Period.MaxDate; dayStart += 86400 {
		dayPeriod := domain.StatsPeriod{MinDate: dayStart, MaxDate: dayStart + 86400}
		stats, err := s.getChannelStatsForRollup(ctx, domain.ChannelStatsRequest{
			ChannelID: req.ChannelID, Period: dayPeriod,
		}, channel)
		if err != nil {
			return domain.ChannelStatsRollupRefreshResult{}, err
		}
		if len(stats.Days) == 0 {
			continue
		}
		var enabled *domain.StatsPercentValue
		if stats.MuteHistoryComplete {
			value := stats.EnabledNotifications
			enabled = &value
		}
		rollup := domain.ChannelStatsRollupDay{
			Day:                  domain.CloneChannelStatsDay(stats.Days[0]),
			Hours:                append([]int(nil), stats.TopHours...),
			MuteHistoryComplete:  stats.MuteHistoryComplete,
			EnabledNotifications: enabled,
			ActorListsComplete:   true,
			AdminActors:          append([]domain.ChannelStatsTopAdmin(nil), stats.TopAdmins...),
			InviterActors:        append([]domain.ChannelStatsTopInviter(nil), stats.TopInviters...),
		}
		s.mu.Lock()
		// Revalidate and extend the lease before mutating the rollup so a worker
		// whose lease was stolen cannot overwrite a newer rollup with stale data.
		lease, ok := s.statsRollupLeases[key]
		if !ok || lease.owner != req.Owner {
			s.mu.Unlock()
			return domain.ChannelStatsRollupRefreshResult{}, fmt.Errorf("channel stats rollup lease lost")
		}
		leaseNow := now + int(time.Since(started).Seconds())
		if expires := leaseNow + req.LeaseTTL; expires > lease.expires {
			lease.expires = expires
			s.statsRollupLeases[key] = lease
		}
		if s.statsRollups == nil {
			s.statsRollups = make(map[int64]map[int]domain.ChannelStatsRollupDay)
		}
		if s.statsRollups[req.ChannelID] == nil {
			s.statsRollups[req.ChannelID] = make(map[int]domain.ChannelStatsRollupDay)
		}
		s.statsRollups[req.ChannelID][rollup.Day.Date] = domain.CloneChannelStatsRollupDay(rollup)
		s.mu.Unlock()
		written++
	}
	completed = true
	return domain.ChannelStatsRollupRefreshResult{Acquired: true, DaysWritten: written}, nil
}

func (s *ChannelStore) GetChannelStatsRollups(_ context.Context, channelID int64, period domain.StatsPeriod) ([]domain.ChannelStatsRollupDay, error) {
	if channelID == 0 || !period.Valid() {
		return nil, domain.ErrChannelInvalid
	}
	dayStart := period.MinDate - period.MinDate%86400
	s.mu.RLock()
	defer s.mu.RUnlock()
	byDay := s.statsRollups[channelID]
	if len(byDay) == 0 {
		return nil, nil
	}
	out := make([]domain.ChannelStatsRollupDay, 0, len(byDay))
	for day, rollup := range byDay {
		if day < dayStart || day >= period.MaxDate {
			continue
		}
		out = append(out, domain.CloneChannelStatsRollupDay(rollup))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Day.Date < out[j].Day.Date })
	return out, nil
}

func (s *ChannelStore) DeleteExpiredChannelStatsRollups(_ context.Context, beforeDay int, limit int) (int, error) {
	if s == nil || limit <= 0 {
		return 0, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	channelIDs := make([]int64, 0, len(s.statsRollups))
	for channelID := range s.statsRollups {
		channelIDs = append(channelIDs, channelID)
	}
	sort.Slice(channelIDs, func(i, j int) bool { return channelIDs[i] < channelIDs[j] })
	deleted := 0
	for _, channelID := range channelIDs {
		byDay := s.statsRollups[channelID]
		days := make([]int, 0, len(byDay))
		for day := range byDay {
			if day < beforeDay {
				days = append(days, day)
			}
		}
		sort.Ints(days)
		for _, day := range days {
			delete(byDay, day)
			deleted++
			if deleted >= limit {
				break
			}
		}
		if len(byDay) == 0 {
			delete(s.statsRollups, channelID)
		}
		if deleted >= limit {
			break
		}
	}
	return deleted, nil
}

func (s *ChannelStore) DeleteExpiredChannelStatsRollupLeases(_ context.Context, now int, limit int) (int, error) {
	if s == nil || limit <= 0 {
		return 0, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	keys := make([]string, 0, len(s.statsRollupLeases))
	for key, lease := range s.statsRollupLeases {
		if lease.expires <= now {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	deleted := 0
	for _, key := range keys {
		delete(s.statsRollupLeases, key)
		deleted++
		if deleted >= limit {
			break
		}
	}
	return deleted, nil
}

func (s *ChannelStore) ListChannelStatsRollupChannelIDs(_ context.Context, afterID int64, limit int) ([]int64, error) {
	if limit <= 0 {
		return nil, domain.ErrChannelInvalid
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]int64, 0, limit)
	for id, channel := range s.channels {
		if channel.Deleted || id <= afterID {
			continue
		}
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}
