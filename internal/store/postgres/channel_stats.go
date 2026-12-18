package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strconv"

	"telesrv/internal/domain"
)

func (s *ChannelStore) GetChannelStats(ctx context.Context, req domain.ChannelStatsRequest) (domain.ChannelStats, error) {
	if req.ViewerUserID == 0 || req.ChannelID == 0 || !req.Period.Valid() {
		return domain.ChannelStats{}, domain.ErrChannelInvalid
	}
	channel, member, err := s.getChannelForMember(ctx, s.db, req.ViewerUserID, req.ChannelID)
	if err != nil {
		return domain.ChannelStats{}, err
	}
	if member.Role != domain.ChannelRoleCreator && member.Role != domain.ChannelRoleAdmin {
		return domain.ChannelStats{}, domain.ErrChannelAdminRequired
	}
	rollups, err := s.GetChannelStatsRollups(ctx, req.ChannelID, req.Period)
	if err != nil {
		return domain.ChannelStats{}, err
	}
	skipDayBuckets := domain.ChannelStatsRollupsCoverPeriod(req.Period, rollups)
	options := channelStatsBuildOptions{SkipDayBuckets: skipDayBuckets}
	// Current-period rollups can carry the historical notification snapshot
	// even when the previous period is not covered; avoid falling back to live
	// notify_settings for an historical period in that case.
	if skipDayBuckets && len(rollups) > 0 {
		muteComplete := true
		for _, rollup := range rollups {
			if !rollup.MuteHistoryComplete {
				muteComplete = false
				break
			}
		}
		if muteComplete {
			options.MuteHistoryComplete = true
			if last := rollups[len(rollups)-1]; last.EnabledNotifications != nil {
				value := *last.EnabledNotifications
				options.SkipNotifications = true
				options.EnabledNotifications = &value
			}
		}
	}
	var periodAggregate domain.ChannelStatsRollupPeriodAggregate
	hasPeriodAggregate := false
	if skipDayBuckets {
		previousPeriod := domain.StatsPeriod{MinDate: req.Period.PreviousMinDate(), MaxDate: req.Period.MinDate}
		if previousPeriod.Valid() {
			previousRollups, prevErr := s.GetChannelStatsRollups(ctx, req.ChannelID, previousPeriod)
			if prevErr != nil {
				return domain.ChannelStats{}, prevErr
			}
			if aggregate, ok := domain.AggregateChannelStatsRollupPeriod(req.Period, rollups, previousRollups); ok {
				periodAggregate = aggregate
				hasPeriodAggregate = true
				options.SkipReactionTotals = true
				options.MuteHistoryComplete = aggregate.MuteHistoryComplete
				if aggregate.ActorListsComplete {
					options.SkipActorLists = true
				}
				if aggregate.EnabledNotifications != nil {
					options.SkipNotifications = true
					value := *aggregate.EnabledNotifications
					options.EnabledNotifications = &value
					if aggregate.MuteHistoryComplete {
						options.SkipMembershipReplay = true
					}
				}
			}
		}
	}
	stats, err := s.buildChannelStats(ctx, channel, req.Period, options)
	if err != nil {
		return domain.ChannelStats{}, err
	}
	domain.ApplyChannelStatsRollups(&stats, rollups)
	if hasPeriodAggregate {
		domain.ApplyChannelStatsRollupPeriodAggregate(&stats, periodAggregate)
	}
	return stats, nil
}

type channelStatsBuildOptions struct {
	SkipDayBuckets       bool
	SkipReactionTotals   bool
	SkipNotifications    bool
	SkipMembershipReplay bool
	SkipActorLists       bool
	FullActorLists       bool
	ActorListsTruncated  *bool
	MuteHistoryComplete  bool
	EnabledNotifications *domain.StatsPercentValue
}

// buildChannelStats computes channel statistics directly without caller
// authorization. The rollup refresh path calls it with a single UTC-day
// period, while GetChannelStats layers available rollups on top.
func (s *ChannelStore) buildChannelStats(ctx context.Context, channel domain.Channel, period domain.StatsPeriod, options channelStatsBuildOptions) (domain.ChannelStats, error) {
	skipDayBuckets := options.SkipDayBuckets
	req := domain.ChannelStatsRequest{ChannelID: channel.ID, Period: period}
	stats := domain.ChannelStats{Channel: channel, Period: period}
	days, dayIndex := newPGStatsDays(req.Period)
	previousMin := req.Period.PreviousMinDate()

	var membership domain.ChannelMembershipReplay
	var membershipEvents []domain.ChannelMemberEvent
	if !options.SkipMembershipReplay {
		var err error
		membership, membershipEvents, err = s.loadPGChannelMembershipStats(ctx, req, days)
		if err != nil {
			return domain.ChannelStats{}, err
		}
		stats.Members = domain.StatsValueAndPrev{
			Current:  float64(membership.Current),
			Previous: float64(membership.Previous),
		}
		for i := range days {
			days[i].Members = membership.DayMembers[i]
			days[i].NewMembers = membership.DayNew[i]
			days[i].NewSources = membership.DaySources[i]
		}
	}
	category := domain.ChannelNotifyScopeKind(channel)
	muteComplete := options.MuteHistoryComplete
	var muteEvents []domain.NotifySettingEvent
	if !muteComplete {
		var err error
		muteComplete, muteEvents, err = s.loadPGNotifyHistory(ctx, req, channel.ID, category)
		if err != nil {
			return domain.ChannelStats{}, err
		}
	}
	stats.MuteHistoryComplete = muteComplete
	notifyResolvedFromHistory := false
	if muteComplete && !skipDayBuckets {
		mutedByDay, err := s.loadPGMutedMembersByDay(ctx, req, channel.ID, category, days, membershipEvents, muteEvents)
		if err != nil {
			return domain.ChannelStats{}, err
		}
		for i := range days {
			days[i].MutedMembers = mutedByDay[i]
		}
		if len(days) > 0 {
			total := membership.Current
			muted := mutedByDay[len(mutedByDay)-1]
			if muted < 0 {
				muted = 0
			}
			if muted > total {
				muted = total
			}
			stats.EnabledNotifications = domain.StatsPercentValue{
				Part:  float64(total - muted),
				Total: float64(total),
			}
			notifyResolvedFromHistory = true
		}
	}

	// Language aggregation always reads the bounded membership ledger baseline
	// in SQL instead of shipping the full active-member ID array to PostgreSQL.
	languageCounts := make(map[string]int)
	languageRows, err := s.db.Query(ctx, `
WITH latest AS (
  SELECT DISTINCT ON (user_id) user_id, event_type
  FROM channel_member_events
  WHERE channel_id = $1 AND event_date < $2
  ORDER BY user_id, event_date DESC, id DESC
)
SELECT COALESCE(u.language_code, ''), count(*)::int
FROM latest
LEFT JOIN users u ON u.id = latest.user_id AND u.deleted_at IS NULL
WHERE latest.event_type = 'join'
GROUP BY COALESCE(u.language_code, '')`, req.ChannelID, req.Period.MaxDate)
	if err != nil {
		return domain.ChannelStats{}, fmt.Errorf("query channel stats languages from membership ledger: %w", err)
	}
	for languageRows.Next() {
		var language string
		var count int
		if err := languageRows.Scan(&language, &count); err != nil {
			languageRows.Close()
			return domain.ChannelStats{}, err
		}
		languageCounts[language] += count
	}
	if err := languageRows.Err(); err != nil {
		languageRows.Close()
		return domain.ChannelStats{}, err
	}
	languageRows.Close()
	stats.Languages = domain.BuildChannelStatsLanguages(languageCounts)

	var currentMessages, previousMessages int
	var currentViews, previousViews int64
	var currentPosters, previousPosters int
	if err := s.db.QueryRow(ctx, `
SELECT
  count(*) FILTER (WHERE message_date >= $2)::int,
  count(*) FILTER (WHERE message_date < $2)::int,
  COALESCE(sum(views_count) FILTER (WHERE message_date >= $2), 0)::bigint,
  COALESCE(sum(views_count) FILTER (WHERE message_date < $2), 0)::bigint,
  count(DISTINCT sender_user_id) FILTER (WHERE message_date >= $2 AND sender_user_id <> 0)::int,
  count(DISTINCT sender_user_id) FILTER (WHERE message_date < $2 AND sender_user_id <> 0)::int
FROM channel_messages
WHERE channel_id = $1
  AND NOT deleted
	AND action = '{}'::jsonb
  AND message_date >= $3
  AND message_date < $4`, req.ChannelID, req.Period.MinDate, previousMin, req.Period.MaxDate).Scan(
		&currentMessages, &previousMessages, &currentViews, &previousViews, &currentPosters, &previousPosters,
	); err != nil {
		return domain.ChannelStats{}, fmt.Errorf("aggregate channel stats messages: %w", err)
	}

	var currentViewers, previousViewers int
	if err := s.db.QueryRow(ctx, `
SELECT
  count(DISTINCT v.viewer_user_id) FILTER (WHERE v.viewed_at >= $2)::int,
  count(DISTINCT v.viewer_user_id) FILTER (WHERE v.viewed_at < $2)::int
FROM channel_message_viewers v
JOIN channel_messages m
  ON m.channel_id = v.channel_id AND m.id = v.message_id
 AND NOT m.deleted AND m.action = '{}'::jsonb
WHERE v.channel_id = $1
  AND v.viewed_at >= $3
  AND v.viewed_at < $4`, req.ChannelID, req.Period.MinDate, previousMin, req.Period.MaxDate).Scan(&currentViewers, &previousViewers); err != nil {
		return domain.ChannelStats{}, fmt.Errorf("aggregate channel stats viewers: %w", err)
	}

	var currentReactions, previousReactions int
	if !options.SkipReactionTotals {
		if err := s.db.QueryRow(ctx, `
SELECT
  count(*) FILTER (WHERE r.reaction_date >= $2)::int,
  count(*) FILTER (WHERE r.reaction_date < $2)::int
FROM channel_message_reactions r
JOIN channel_messages m ON m.channel_id = r.channel_id AND m.id = r.message_id
WHERE m.channel_id = $1
  AND NOT m.deleted
	AND m.action = '{}'::jsonb
  AND r.reaction_date >= $3
  AND r.reaction_date < $4`, req.ChannelID, req.Period.MinDate, previousMin, req.Period.MaxDate).Scan(&currentReactions, &previousReactions); err != nil {
			return domain.ChannelStats{}, fmt.Errorf("aggregate channel stats reactions: %w", err)
		}
	}

	var currentShares, previousShares int
	if err := s.db.QueryRow(ctx, `
SELECT
  count(*) FILTER (WHERE src.message_date >= $2)::int,
  count(*) FILTER (WHERE src.message_date < $2)::int
FROM channel_messages f
JOIN channels destination ON destination.id = f.channel_id
JOIN channel_messages src
  ON src.channel_id = $1
 AND src.id::text = f.fwd_from #>> '{ChannelPost}'
 AND NOT src.deleted
	AND src.action = '{}'::jsonb
WHERE NOT f.deleted
  AND NOT destination.deleted
  AND (destination.broadcast OR destination.megagroup)
  AND btrim(COALESCE(destination.username, '')) <> ''
  AND f.fwd_from #>> '{From,Type}' = $5
  AND f.fwd_from #>> '{From,ID}' = $6
  AND src.message_date >= $3
  AND src.message_date < $4`, req.ChannelID, req.Period.MinDate, previousMin, req.Period.MaxDate,
		string(domain.PeerTypeChannel), strconv.FormatInt(req.ChannelID, 10)).Scan(&currentShares, &previousShares); err != nil {
		return domain.ChannelStats{}, fmt.Errorf("aggregate channel stats shares: %w", err)
	}

	stats.Messages = domain.StatsValueAndPrev{Current: float64(currentMessages), Previous: float64(previousMessages)}
	stats.Viewers = domain.StatsValueAndPrev{Current: float64(currentViewers), Previous: float64(previousViewers)}
	stats.Posters = domain.StatsValueAndPrev{Current: float64(currentPosters), Previous: float64(previousPosters)}
	stats.ViewsPerPost = pgStatsAverage(currentViews, currentMessages, previousViews, previousMessages)
	stats.SharesPerPost = pgStatsAverage(int64(currentShares), currentMessages, int64(previousShares), previousMessages)
	stats.ReactionsPerPost = pgStatsAverage(int64(currentReactions), currentMessages, int64(previousReactions), previousMessages)

	if !skipDayBuckets {
		messageRows, err := s.db.Query(ctx, `
SELECT (message_date / 86400) * 86400 AS day,
       count(*)::int,
       count(DISTINCT sender_user_id) FILTER (WHERE sender_user_id <> 0)::int
FROM channel_messages
WHERE channel_id = $1 AND NOT deleted AND action = '{}'::jsonb AND message_date >= $2 AND message_date < $3
GROUP BY day
ORDER BY day`, req.ChannelID, req.Period.MinDate, req.Period.MaxDate)
		if err != nil {
			return domain.ChannelStats{}, fmt.Errorf("query channel stats days: %w", err)
		}
		for messageRows.Next() {
			var date, messages, posters int
			if err := messageRows.Scan(&date, &messages, &posters); err != nil {
				messageRows.Close()
				return domain.ChannelStats{}, err
			}
			if i, ok := dayIndex[date]; ok {
				days[i].Messages, days[i].Posters = messages, posters
			}
		}
		if err := messageRows.Err(); err != nil {
			messageRows.Close()
			return domain.ChannelStats{}, err
		}
		messageRows.Close()

		kindsRows, err := s.db.Query(ctx, `
WITH classified AS (
  SELECT (message_date / 86400) * 86400 AS day,
         CASE
           WHEN action IS NOT NULL AND btrim(COALESCE(action::text, '')) NOT IN ('', '{}', 'null') THEN 'service'
           WHEN media IS NULL OR media = '{}'::jsonb OR COALESCE(media->>'kind', '') = '' THEN 'text'
           WHEN media->>'kind' = 'photo' THEN 'photo'
           WHEN media->>'kind' = 'poll' THEN 'poll'
           WHEN media->>'kind' = 'story' THEN 'story'
           WHEN media->>'kind' = 'web_page' THEN 'text'
           WHEN media->>'kind' = 'document' AND (media->'document') IS NULL THEN 'other_media'
           WHEN media->>'kind' = 'document' THEN (
             CASE
               WHEN EXISTS (
                 SELECT 1 FROM jsonb_array_elements(COALESCE(media #> '{document,attributes}', '[]'::jsonb)) AS attr
                 WHERE attr->>'kind' IN ('sticker', 'custom_emoji')
               ) THEN 'sticker'
               WHEN lower(COALESCE(media #>> '{document,mime_type}', '')) = 'video/mp4'
                 AND EXISTS (
                   SELECT 1 FROM jsonb_array_elements(COALESCE(media #> '{document,attributes}', '[]'::jsonb)) AS attr
                   WHERE attr->>'kind' = 'animated'
                 )
                 AND EXISTS (
                   SELECT 1 FROM jsonb_array_elements(COALESCE(media #> '{document,attributes}', '[]'::jsonb)) AS attr
                   WHERE attr->>'kind' = 'video'
                     AND COALESCE((attr->>'round_message')::boolean, false) = false
                     AND COALESCE((attr->>'w')::int, 0) > 0
                     AND COALESCE((attr->>'h')::int, 0) > 0
                     AND COALESCE((attr->>'duration')::double precision, 0) > 0
                 ) THEN 'gif'
               WHEN EXISTS (
                 SELECT 1 FROM jsonb_array_elements(COALESCE(media #> '{document,attributes}', '[]'::jsonb)) AS attr
                 WHERE attr->>'kind' = 'audio'
               ) THEN (
                 CASE WHEN EXISTS (
                   SELECT 1 FROM jsonb_array_elements(COALESCE(media #> '{document,attributes}', '[]'::jsonb)) AS attr
                   WHERE attr->>'kind' = 'audio' AND COALESCE((attr->>'voice')::boolean, false)
                 ) THEN 'voice' ELSE 'music' END
               )
               WHEN EXISTS (
                 SELECT 1 FROM jsonb_array_elements(COALESCE(media #> '{document,attributes}', '[]'::jsonb)) AS attr
                 WHERE attr->>'kind' = 'video'
               ) THEN (
                 CASE WHEN EXISTS (
                   SELECT 1 FROM jsonb_array_elements(COALESCE(media #> '{document,attributes}', '[]'::jsonb)) AS attr
                   WHERE attr->>'kind' = 'video' AND COALESCE((attr->>'round_message')::boolean, false)
                 ) THEN 'round_video' ELSE 'video' END
               )
               ELSE 'file'
             END
           )
           ELSE 'other_media'
         END AS kind
  FROM channel_messages
  WHERE channel_id = $1 AND NOT deleted AND message_date >= $2 AND message_date < $3
)
SELECT day, kind, count(*)::int
FROM classified
GROUP BY day, kind
ORDER BY day, kind`, req.ChannelID, req.Period.MinDate, req.Period.MaxDate)
		if err != nil {
			return domain.ChannelStats{}, fmt.Errorf("query channel stats message kinds: %w", err)
		}
		for kindsRows.Next() {
			var date, count int
			var kind string
			if err := kindsRows.Scan(&date, &kind, &count); err != nil {
				kindsRows.Close()
				return domain.ChannelStats{}, err
			}
			i, ok := dayIndex[date]
			if !ok {
				continue
			}
			addPGStatsMessageKindCount(&days[i], kind, count)
		}
		if err := kindsRows.Err(); err != nil {
			kindsRows.Close()
			return domain.ChannelStats{}, err
		}
		kindsRows.Close()

		viewerRows, err := s.db.Query(ctx, `
SELECT (v.viewed_at / 86400) * 86400 AS day,
       count(DISTINCT v.viewer_user_id)::int,
       count(*)::int
FROM channel_message_viewers v
JOIN channel_messages m
  ON m.channel_id = v.channel_id AND m.id = v.message_id
 AND NOT m.deleted AND m.action = '{}'::jsonb
WHERE v.channel_id = $1 AND v.viewed_at >= $2 AND v.viewed_at < $3
GROUP BY day`, req.ChannelID, req.Period.MinDate, req.Period.MaxDate)
		if err != nil {
			return domain.ChannelStats{}, fmt.Errorf("query channel stats viewer days: %w", err)
		}
		for viewerRows.Next() {
			var date, viewers, views int
			if err := viewerRows.Scan(&date, &viewers, &views); err != nil {
				viewerRows.Close()
				return domain.ChannelStats{}, err
			}
			if i, ok := dayIndex[date]; ok {
				days[i].Viewers = viewers
				days[i].Views = views
			}
		}
		if err := viewerRows.Err(); err != nil {
			viewerRows.Close()
			return domain.ChannelStats{}, err
		}
		viewerRows.Close()

		viewSourcesByDay := make([]map[domain.ChannelMessageViewSource]int, len(days))
		sourceRows, err := s.db.Query(ctx, `
SELECT (v.viewed_at / 86400) * 86400 AS day,
       COALESCE(v.source_kind, 'unknown') AS source_kind,
       count(*)::int
FROM channel_message_viewers v
JOIN channel_messages m
  ON m.channel_id = v.channel_id AND m.id = v.message_id
 AND NOT m.deleted AND m.action = '{}'::jsonb
WHERE v.channel_id = $1 AND v.viewed_at >= $2 AND v.viewed_at < $3
GROUP BY day, COALESCE(v.source_kind, 'unknown')
ORDER BY day, COALESCE(v.source_kind, 'unknown')`, req.ChannelID, req.Period.MinDate, req.Period.MaxDate)
		if err != nil {
			return domain.ChannelStats{}, fmt.Errorf("query channel stats view sources: %w", err)
		}
		for sourceRows.Next() {
			var date, count int
			var source string
			if err := sourceRows.Scan(&date, &source, &count); err != nil {
				sourceRows.Close()
				return domain.ChannelStats{}, err
			}
			if i, ok := dayIndex[date]; ok {
				if viewSourcesByDay[i] == nil {
					viewSourcesByDay[i] = make(map[domain.ChannelMessageViewSource]int)
				}
				viewSourcesByDay[i][domain.NormalizeChannelMessageViewSource(domain.ChannelMessageViewSource(source))] += count
			}
		}
		if err := sourceRows.Err(); err != nil {
			sourceRows.Close()
			return domain.ChannelStats{}, err
		}
		sourceRows.Close()
		for i := range days {
			days[i].ViewSources = domain.BuildChannelStatsViewSources(viewSourcesByDay[i])
		}

		reactionRows, err := s.db.Query(ctx, `
SELECT (r.reaction_date / 86400) * 86400 AS day, r.reaction_type, r.reaction_value, count(*)::int
FROM channel_message_reactions r
JOIN channel_messages m ON m.channel_id = r.channel_id AND m.id = r.message_id
WHERE m.channel_id = $1 AND NOT m.deleted AND m.action = '{}'::jsonb
  AND r.reaction_date >= $2 AND r.reaction_date < $3
GROUP BY day, r.reaction_type, r.reaction_value
ORDER BY day, r.reaction_type, r.reaction_value`, req.ChannelID, req.Period.MinDate, req.Period.MaxDate)
		if err != nil {
			return domain.ChannelStats{}, fmt.Errorf("query channel stats reaction days: %w", err)
		}
		for reactionRows.Next() {
			var date, count int
			var reactionType, reactionValue string
			if err := reactionRows.Scan(&date, &reactionType, &reactionValue, &count); err != nil {
				reactionRows.Close()
				return domain.ChannelStats{}, err
			}
			reaction, ok := domain.MessageReactionFromValue(domain.MessageReactionType(reactionType), reactionValue)
			if !ok {
				reactionRows.Close()
				return domain.ChannelStats{}, fmt.Errorf("invalid persisted channel stats reaction %q/%q", reactionType, reactionValue)
			}
			if i, ok := dayIndex[date]; ok {
				days[i].Reactions += count
				days[i].ByReaction = append(days[i].ByReaction, domain.StatsReactionCount{Reaction: reaction, Count: count})
			}
		}
		if err := reactionRows.Err(); err != nil {
			reactionRows.Close()
			return domain.ChannelStats{}, err
		}
		reactionRows.Close()

		shareRows, err := s.db.Query(ctx, `
SELECT (f.message_date / 86400) * 86400 AS day, count(*)::int
FROM channel_messages f
JOIN channels destination ON destination.id = f.channel_id
JOIN channel_messages src
  ON src.channel_id = $1
 AND src.id::text = f.fwd_from #>> '{ChannelPost}'
 AND NOT src.deleted
	AND src.action = '{}'::jsonb
WHERE NOT f.deleted
  AND NOT destination.deleted
  AND (destination.broadcast OR destination.megagroup)
  AND btrim(COALESCE(destination.username, '')) <> ''
  AND f.fwd_from #>> '{From,Type}' = $4
  AND f.fwd_from #>> '{From,ID}' = $5
  AND f.message_date >= $2 AND f.message_date < $3
GROUP BY day`, req.ChannelID, req.Period.MinDate, req.Period.MaxDate,
			string(domain.PeerTypeChannel), strconv.FormatInt(req.ChannelID, 10))
		if err != nil {
			return domain.ChannelStats{}, fmt.Errorf("query channel stats share days: %w", err)
		}
		for shareRows.Next() {
			var date, shares int
			if err := shareRows.Scan(&date, &shares); err != nil {
				shareRows.Close()
				return domain.ChannelStats{}, err
			}
			if i, ok := dayIndex[date]; ok {
				days[i].Shares = shares
			}
		}
		if err := shareRows.Err(); err != nil {
			shareRows.Close()
			return domain.ChannelStats{}, err
		}
		shareRows.Close()

		messageHours := make([]int, 24)
		weekdays := make([]int, 7)
		hourRows, err := s.db.Query(ctx, `
SELECT ((message_date / 3600) % 24)::int AS hour,
       ((message_date / 86400 + 4) % 7)::int AS weekday,
       count(*)::int
FROM channel_messages
WHERE channel_id = $1 AND NOT deleted AND action = '{}'::jsonb
  AND message_date >= $2 AND message_date < $3
GROUP BY hour, weekday`, req.ChannelID, req.Period.MinDate, req.Period.MaxDate)
		if err != nil {
			return domain.ChannelStats{}, fmt.Errorf("query channel stats message hours: %w", err)
		}
		for hourRows.Next() {
			var hour, weekday, count int
			if err := hourRows.Scan(&hour, &weekday, &count); err != nil {
				hourRows.Close()
				return domain.ChannelStats{}, err
			}
			if hour >= 0 && hour < 24 {
				messageHours[hour] += count
			}
			if weekday >= 0 && weekday < 7 {
				weekdays[weekday] += count
			}
		}
		if err := hourRows.Err(); err != nil {
			hourRows.Close()
			return domain.ChannelStats{}, err
		}
		hourRows.Close()
		stats.Weekdays = weekdays
		if channel.Broadcast {
			viewHours := make([]int, 24)
			viewHourRows, err := s.db.Query(ctx, `
SELECT ((v.viewed_at / 3600) % 24)::int AS hour, count(*)::int
FROM channel_message_viewers v
JOIN channel_messages m
  ON m.channel_id = v.channel_id AND m.id = v.message_id
 AND NOT m.deleted AND m.action = '{}'::jsonb
WHERE v.channel_id = $1 AND v.viewed_at >= $2 AND v.viewed_at < $3
GROUP BY hour`, req.ChannelID, req.Period.MinDate, req.Period.MaxDate)
			if err != nil {
				return domain.ChannelStats{}, fmt.Errorf("query channel stats view hours: %w", err)
			}
			for viewHourRows.Next() {
				var hour, count int
				if err := viewHourRows.Scan(&hour, &count); err != nil {
					viewHourRows.Close()
					return domain.ChannelStats{}, err
				}
				if hour >= 0 && hour < 24 {
					viewHours[hour] += count
				}
			}
			if err := viewHourRows.Err(); err != nil {
				viewHourRows.Close()
				return domain.ChannelStats{}, err
			}
			viewHourRows.Close()
			stats.TopHours = viewHours
		} else {
			stats.TopHours = messageHours
		}
	}

	if err := s.populatePGChannelAdminStats(ctx, req, days, dayIndex, &stats, options); err != nil {
		return domain.ChannelStats{}, err
	}
	if err := s.populatePGChannelStoryStats(ctx, req, channel, days, dayIndex, &stats, skipDayBuckets); err != nil {
		return domain.ChannelStats{}, err
	}
	stats.StoryStatsResolved = true
	if options.SkipNotifications && options.EnabledNotifications != nil {
		stats.EnabledNotifications = domain.StatsPercentValue{
			Part:  options.EnabledNotifications.Part,
			Total: options.EnabledNotifications.Total,
		}
	} else if !notifyResolvedFromHistory {
		if err := s.populatePGChannelNotifications(ctx, req, channel, &stats); err != nil {
			return domain.ChannelStats{}, err
		}
	}
	sortPGStatsReactions(days)
	stats.Days = days

	topRows, err := s.db.Query(ctx, `
SELECT sender_user_id, count(*)::int,
       CASE WHEN count(*) = 0 THEN 0 ELSE (sum(char_length(body)) / count(*))::int END
FROM channel_messages
WHERE channel_id = $1 AND NOT deleted AND action = '{}'::jsonb AND sender_user_id <> 0
  AND message_date >= $2 AND message_date < $3
GROUP BY sender_user_id
ORDER BY count(*) DESC, sender_user_id
LIMIT $4`, req.ChannelID, req.Period.MinDate, req.Period.MaxDate, domain.MaxChannelStatsTopPosters)
	if err != nil {
		return domain.ChannelStats{}, fmt.Errorf("query channel stats top posters: %w", err)
	}
	for topRows.Next() {
		var item domain.ChannelStatsTopPoster
		if err := topRows.Scan(&item.UserID, &item.Messages, &item.AvgChars); err != nil {
			topRows.Close()
			return domain.ChannelStats{}, err
		}
		stats.TopPosters = append(stats.TopPosters, item)
	}
	if err := topRows.Err(); err != nil {
		topRows.Close()
		return domain.ChannelStats{}, err
	}
	topRows.Close()

	recentRows, err := s.db.Query(ctx, `
SELECT src.id, src.message_date, src.views_count,
       (SELECT count(*)::int
          FROM channel_messages f
          JOIN channels destination ON destination.id = f.channel_id
         WHERE NOT f.deleted AND NOT destination.deleted
           AND (destination.broadcast OR destination.megagroup)
           AND btrim(COALESCE(destination.username, '')) <> ''
           AND f.fwd_from #>> '{From,Type}' = $3
           AND f.fwd_from #>> '{From,ID}' = $4
           AND f.fwd_from #>> '{ChannelPost}' = src.id::text),
       (SELECT count(*)::int FROM channel_message_reactions r
         WHERE r.channel_id = src.channel_id AND r.message_id = src.id)
FROM channel_messages src
WHERE src.channel_id = $1 AND NOT src.deleted AND src.action = '{}'::jsonb
ORDER BY src.message_date DESC, src.id DESC
LIMIT $2`, req.ChannelID, domain.MaxChannelStatsRecentPosts,
		string(domain.PeerTypeChannel), strconv.FormatInt(req.ChannelID, 10))
	if err != nil {
		return domain.ChannelStats{}, fmt.Errorf("query channel stats recent posts: %w", err)
	}
	for recentRows.Next() {
		var item domain.ChannelStatsRecentPost
		if err := recentRows.Scan(&item.MessageID, &item.Date, &item.Views, &item.Forwards, &item.Reactions); err != nil {
			recentRows.Close()
			return domain.ChannelStats{}, err
		}
		stats.RecentPosts = append(stats.RecentPosts, item)
	}
	if err := recentRows.Err(); err != nil {
		recentRows.Close()
		return domain.ChannelStats{}, err
	}
	recentRows.Close()
	return stats, nil
}

func (s *ChannelStore) populatePGChannelAdminStats(
	ctx context.Context,
	req domain.ChannelStatsRequest,
	days []domain.ChannelStatsDay,
	dayIndex map[int]int,
	stats *domain.ChannelStats,
	options channelStatsBuildOptions,
) error {
	if !options.SkipDayBuckets {
		actionRows, err := s.db.Query(ctx, `
SELECT (event_date / 86400) * 86400 AS day,
       count(*) FILTER (WHERE event_type = 'delete_message')::int,
       count(*) FILTER (WHERE event_type = 'edit_message')::int,
       count(*) FILTER (WHERE event_type IN ('participant_ban', 'participant_kick'))::int
FROM channel_admin_log_events
WHERE channel_id = $1 AND event_date >= $2 AND event_date < $3
GROUP BY day`, req.ChannelID, req.Period.MinDate, req.Period.MaxDate)
		if err != nil {
			return fmt.Errorf("query channel stats action days: %w", err)
		}
		for actionRows.Next() {
			var date, deleted, edited, blocked int
			if err := actionRows.Scan(&date, &deleted, &edited, &blocked); err != nil {
				actionRows.Close()
				return err
			}
			if i, ok := dayIndex[date]; ok {
				days[i].ActionsDeleted = deleted
				days[i].ActionsEdited = edited
				days[i].ActionsBlocked = blocked
			}
		}
		if err := actionRows.Err(); err != nil {
			actionRows.Close()
			return err
		}
		actionRows.Close()
	}

	if !options.SkipActorLists {
		actorLimit := domain.MaxChannelStatsTopAdmins
		inviterLimit := domain.MaxChannelStatsTopInviters
		if options.FullActorLists {
			actorLimit = domain.MaxChannelStatsRollupActors
			inviterLimit = domain.MaxChannelStatsRollupActors
		}
		actorQueryLimit := actorLimit
		inviterQueryLimit := inviterLimit
		if options.FullActorLists {
			// Fetch one extra row so rollups can distinguish an exact cap from
			// a truncated actor list and avoid claiming completeness falsely.
			actorQueryLimit++
			inviterQueryLimit++
		}
		adminRows, err := s.db.Query(ctx, `
SELECT actor_user_id,
       count(*) FILTER (WHERE event_type = 'delete_message')::int,
       count(*) FILTER (WHERE event_type = 'participant_kick')::int,
       count(*) FILTER (WHERE event_type = 'participant_ban')::int
FROM channel_admin_log_events
WHERE channel_id = $1 AND event_date >= $2 AND event_date < $3 AND actor_user_id <> 0
  AND event_type IN ('delete_message', 'participant_kick', 'participant_ban')
GROUP BY actor_user_id
ORDER BY (count(*) FILTER (WHERE event_type = 'delete_message') + count(*) FILTER (WHERE event_type = 'participant_kick') + count(*) FILTER (WHERE event_type = 'participant_ban')) DESC,
         actor_user_id ASC
LIMIT $4`, req.ChannelID, req.Period.MinDate, req.Period.MaxDate, actorQueryLimit)
		if err != nil {
			return fmt.Errorf("query channel stats top admins: %w", err)
		}
		for adminRows.Next() {
			var item domain.ChannelStatsTopAdmin
			if err := adminRows.Scan(&item.UserID, &item.Deleted, &item.Kicked, &item.Banned); err != nil {
				adminRows.Close()
				return err
			}
			stats.TopAdmins = append(stats.TopAdmins, item)
		}
		if err := adminRows.Err(); err != nil {
			adminRows.Close()
			return err
		}
		adminRows.Close()
		if len(stats.TopAdmins) > actorLimit {
			stats.TopAdmins = stats.TopAdmins[:actorLimit]
			if options.ActorListsTruncated != nil {
				*options.ActorListsTruncated = true
			}
		}

		inviterRows, err := s.db.Query(ctx, `
SELECT inviter_user_id, count(*)::int
FROM channel_member_events
WHERE channel_id = $1 AND event_type = 'join'
  AND event_date >= $2 AND event_date < $3
  AND inviter_user_id <> 0 AND inviter_user_id <> user_id
GROUP BY inviter_user_id
ORDER BY count(*) DESC, inviter_user_id ASC
LIMIT $4`, req.ChannelID, req.Period.MinDate, req.Period.MaxDate, inviterQueryLimit)
		if err != nil {
			return fmt.Errorf("query channel stats top inviters: %w", err)
		}
		for inviterRows.Next() {
			var item domain.ChannelStatsTopInviter
			if err := inviterRows.Scan(&item.UserID, &item.Invitations); err != nil {
				inviterRows.Close()
				return err
			}
			stats.TopInviters = append(stats.TopInviters, item)
		}
		if err := inviterRows.Err(); err != nil {
			inviterRows.Close()
			return err
		}
		inviterRows.Close()
		if len(stats.TopInviters) > inviterLimit {
			stats.TopInviters = stats.TopInviters[:inviterLimit]
			if options.ActorListsTruncated != nil {
				*options.ActorListsTruncated = true
			}
		}
	}
	return nil
}

func (s *ChannelStore) populatePGChannelNotifications(
	ctx context.Context,
	req domain.ChannelStatsRequest,
	channel domain.Channel,
	stats *domain.ChannelStats,
) error {
	category := string(domain.NotifyScopeChats)
	if channel.Broadcast {
		category = string(domain.NotifyScopeBroadcasts)
	}
	var total, muted int
	if err := s.db.QueryRow(ctx, `
WITH latest AS (
  SELECT DISTINCT ON (user_id) user_id, event_type
  FROM channel_member_events
  WHERE channel_id = $1 AND event_date < $2
  ORDER BY user_id, event_date DESC, id DESC
), active AS (
  SELECT user_id FROM latest WHERE event_type = 'join'
)
SELECT count(*)::int,
       count(*) FILTER (WHERE COALESCE(peer.mute_until, category.mute_until) IS NOT NULL
                          AND COALESCE(peer.mute_until, category.mute_until) > $3)::int
FROM active a
LEFT JOIN notify_settings peer
  ON peer.owner_user_id = a.user_id
 AND peer.scope_kind = 'peer'
 AND peer.peer_type = 'channel'
 AND peer.peer_id = $4
 AND peer.topic_id = 0
LEFT JOIN notify_settings category
  ON category.owner_user_id = a.user_id
 AND category.scope_kind = $5
 AND category.peer_type = ''
 AND category.peer_id = 0
 AND category.topic_id = 0`, req.ChannelID, req.Period.MaxDate, req.Period.MaxDate-1, req.ChannelID, category).Scan(&total, &muted); err != nil {
		return fmt.Errorf("query channel stats notifications: %w", err)
	}
	enabled := total - muted
	if enabled < 0 {
		enabled = 0
	}
	stats.EnabledNotifications = domain.StatsPercentValue{Part: float64(enabled), Total: float64(total)}
	return nil
}

func (s *ChannelStore) loadPGNotifyHistory(
	ctx context.Context,
	req domain.ChannelStatsRequest,
	channelID int64,
	category domain.NotifyScopeKind,
) (bool, []domain.NotifySettingEvent, error) {
	var historyStart int
	var legacyPresent bool
	if err := s.db.QueryRow(ctx, `
SELECT COALESCE(MAX(history_start), 0), COALESCE(bool_or(legacy_settings_present), false)
FROM notify_setting_history_meta
WHERE id = 1`).Scan(&historyStart, &legacyPresent); err != nil {
		return false, nil, fmt.Errorf("query notify history coverage: %w", err)
	}
	if legacyPresent && req.Period.MinDate < historyStart {
		return false, nil, nil
	}
	rows, err := s.db.Query(ctx, `
WITH latest AS (
  SELECT DISTINCT ON (user_id) user_id, event_type
  FROM channel_member_events
  WHERE channel_id = $1 AND event_date < $2
  ORDER BY user_id, event_date DESC, id DESC
), candidates AS (
  SELECT user_id FROM latest WHERE event_type = 'join'
  UNION
  SELECT DISTINCT user_id
  FROM channel_member_events
  WHERE channel_id = $1 AND event_date >= $3 AND event_date < $2
)
SELECT n.owner_user_id, n.event_type, n.event_date, n.scope_kind, n.peer_type, n.peer_id, n.topic_id, n.mute_until
FROM notify_setting_events n
JOIN candidates c ON c.user_id = n.owner_user_id
WHERE n.event_date < $2
  AND n.event_type IN ('update', 'reset')
  AND (
    n.event_type = 'reset'
    OR (n.scope_kind = 'peer' AND n.peer_type = 'channel' AND n.peer_id = $1 AND n.topic_id = 0)
    OR (n.scope_kind = $4 AND n.peer_type = '' AND n.peer_id = 0 AND n.topic_id = 0)
  )
ORDER BY n.owner_user_id, n.event_date, n.id`, channelID, req.Period.MaxDate, req.Period.MinDate, string(category))
	if err != nil {
		return false, nil, fmt.Errorf("query notify setting history: %w", err)
	}
	events := make([]domain.NotifySettingEvent, 0)
	for rows.Next() {
		var event domain.NotifySettingEvent
		var eventType, scopeKind, peerType string
		var peerID int64
		var topicID int
		var muteUntil sql.NullInt32
		if err := rows.Scan(&event.OwnerUserID, &eventType, &event.Date, &scopeKind, &peerType, &peerID, &topicID, &muteUntil); err != nil {
			rows.Close()
			return false, nil, err
		}
		event.Type = domain.NotifySettingEventType(eventType)
		if eventType == string(domain.NotifySettingEventUpdate) {
			event.Scope.Kind = domain.NotifyScopeKind(scopeKind)
			if event.Scope.Kind == domain.NotifyScopePeer {
				event.Scope.Peer = domain.Peer{Type: domain.PeerType(peerType), ID: peerID}
				event.Scope.TopicID = topicID
			}
		}
		if muteUntil.Valid {
			value := int(muteUntil.Int32)
			event.MuteUntil = &value
		}
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return false, nil, err
	}
	rows.Close()
	return true, events, nil
}

func (s *ChannelStore) loadPGChannelMembershipStats(
	ctx context.Context,
	req domain.ChannelStatsRequest,
	days []domain.ChannelStatsDay,
) (domain.ChannelMembershipReplay, []domain.ChannelMemberEvent, error) {
	var baselineCount int
	if err := s.db.QueryRow(ctx, `
SELECT count(*)::int
FROM (
  SELECT DISTINCT ON (user_id) user_id, event_type
  FROM channel_member_events
  WHERE channel_id = $1 AND event_date < $2
  ORDER BY user_id, event_date DESC, id DESC
) latest
WHERE event_type = 'join'`, req.ChannelID, req.Period.MinDate).Scan(&baselineCount); err != nil {
		return domain.ChannelMembershipReplay{}, nil, fmt.Errorf("count channel stats membership baseline: %w", err)
	}

	eventRows, err := s.db.Query(ctx, `
SELECT user_id, event_type, event_date, source_kind
FROM channel_member_events
WHERE channel_id = $1 AND event_date >= $2 AND event_date < $3
ORDER BY event_date, id`, req.ChannelID, req.Period.MinDate, req.Period.MaxDate)
	if err != nil {
		return domain.ChannelMembershipReplay{}, nil, fmt.Errorf("query channel stats membership events: %w", err)
	}
	events := make([]domain.ChannelMemberEvent, 0)
	for eventRows.Next() {
		var event domain.ChannelMemberEvent
		var eventType, source string
		if err := eventRows.Scan(&event.UserID, &eventType, &event.Date, &source); err != nil {
			eventRows.Close()
			return domain.ChannelMembershipReplay{}, nil, err
		}
		event.Type = domain.ChannelMemberEventType(eventType)
		event.Source = domain.ChannelMemberSource(source)
		events = append(events, event)
	}
	if err := eventRows.Err(); err != nil {
		eventRows.Close()
		return domain.ChannelMembershipReplay{}, nil, err
	}
	eventRows.Close()

	// Replay only the state of users that appear in the bounded period event
	// list. Baseline active members without period events contribute only to
	// the scalar baseline count, so the query never materializes the full
	// active-member set or per-day identity arrays.
	periodUsers := make([]int64, 0)
	seenUsers := make(map[int64]struct{})
	for _, event := range events {
		if event.UserID == 0 {
			continue
		}
		if _, ok := seenUsers[event.UserID]; ok {
			continue
		}
		seenUsers[event.UserID] = struct{}{}
		periodUsers = append(periodUsers, event.UserID)
	}
	active := make(map[int64]struct{})
	if len(periodUsers) > 0 {
		baselineRows, err := s.db.Query(ctx, `
SELECT DISTINCT ON (user_id) user_id, event_type
FROM channel_member_events
WHERE channel_id = $1 AND user_id = ANY($2::bigint[]) AND event_date < $3
ORDER BY user_id, event_date DESC, id DESC`, req.ChannelID, periodUsers, req.Period.MinDate)
		if err != nil {
			return domain.ChannelMembershipReplay{}, nil, fmt.Errorf("query channel stats membership baseline states: %w", err)
		}
		for baselineRows.Next() {
			var userID int64
			var eventType string
			if err := baselineRows.Scan(&userID, &eventType); err != nil {
				baselineRows.Close()
				return domain.ChannelMembershipReplay{}, nil, err
			}
			if domain.ChannelMemberEventType(eventType) == domain.ChannelMemberEventJoin {
				active[userID] = struct{}{}
			}
		}
		if err := baselineRows.Err(); err != nil {
			baselineRows.Close()
			return domain.ChannelMembershipReplay{}, nil, err
		}
		baselineRows.Close()
	}

	activeCount := baselineCount
	out := domain.ChannelMembershipReplay{
		Previous:   baselineCount,
		DayMembers: make([]int, len(days)),
		DayNew:     make([]int, len(days)),
		DaySources: make([][]domain.ChannelStatsSourceCount, len(days)),
	}
	eventIdx := 0
	for i := range days {
		dayEnd := days[i].Date + 86400 - 1
		if dayEnd >= req.Period.MaxDate {
			dayEnd = req.Period.MaxDate - 1
		}
		var sources map[domain.ChannelMemberSource]int
		for eventIdx < len(events) && events[eventIdx].Date <= dayEnd {
			event := events[eventIdx]
			eventIdx++
			if event.Date < req.Period.MinDate || event.Date >= req.Period.MaxDate || event.UserID == 0 {
				continue
			}
			switch {
			case event.Type == domain.ChannelMemberEventJoin:
				if _, exists := active[event.UserID]; !exists {
					active[event.UserID] = struct{}{}
					activeCount++
				}
				out.DayNew[i]++
				if sources == nil {
					sources = make(map[domain.ChannelMemberSource]int)
				}
				sources[domain.NormalizeChannelMemberSource(event.Source)]++
			case event.Type.IsExit():
				if _, exists := active[event.UserID]; exists {
					delete(active, event.UserID)
					activeCount--
				}
			}
		}
		out.DayMembers[i] = activeCount
		out.DaySources[i] = domain.BuildChannelStatsSources(sources)
	}
	out.Current = activeCount
	return out, events, nil
}

func (s *ChannelStore) GetChannelMessageStats(ctx context.Context, req domain.ChannelMessageStatsRequest) (domain.ChannelMessageStats, error) {
	if req.ViewerUserID == 0 || req.ChannelID == 0 || req.MessageID <= 0 ||
		req.MessageID > domain.MaxMessageBoxID || !req.Period.Valid() {
		return domain.ChannelMessageStats{}, domain.ErrMessageIDInvalid
	}
	channel, member, err := s.getChannelForMember(ctx, s.db, req.ViewerUserID, req.ChannelID)
	if err != nil {
		return domain.ChannelMessageStats{}, err
	}
	if member.Role != domain.ChannelRoleCreator && member.Role != domain.ChannelRoleAdmin {
		return domain.ChannelMessageStats{}, domain.ErrChannelAdminRequired
	}
	message, err := s.getChannelMessage(ctx, s.db, req.ChannelID, req.MessageID)
	if err != nil || message.Deleted {
		return domain.ChannelMessageStats{}, domain.ErrMessageIDInvalid
	}
	days, dayIndex := newPGStatsDays(req.Period)
	viewRows, err := s.db.Query(ctx, `
SELECT (viewed_at / 86400) * 86400 AS day, count(*)::int
FROM channel_message_viewers
WHERE channel_id = $1 AND message_id = $2 AND viewed_at >= $3 AND viewed_at < $4
GROUP BY day`, req.ChannelID, req.MessageID, req.Period.MinDate, req.Period.MaxDate)
	if err != nil {
		return domain.ChannelMessageStats{}, fmt.Errorf("query channel message stats views: %w", err)
	}
	for viewRows.Next() {
		var date, count int
		if err := viewRows.Scan(&date, &count); err != nil {
			viewRows.Close()
			return domain.ChannelMessageStats{}, err
		}
		if i, ok := dayIndex[date]; ok {
			days[i].Views = count
		}
	}
	if err := viewRows.Err(); err != nil {
		viewRows.Close()
		return domain.ChannelMessageStats{}, err
	}
	viewRows.Close()

	reactionRows, err := s.db.Query(ctx, `
SELECT (reaction_date / 86400) * 86400 AS day, reaction_type, reaction_value, count(*)::int
FROM channel_message_reactions
WHERE channel_id = $1 AND message_id = $2 AND reaction_date >= $3 AND reaction_date < $4
GROUP BY day, reaction_type, reaction_value
ORDER BY day, reaction_type, reaction_value`, req.ChannelID, req.MessageID, req.Period.MinDate, req.Period.MaxDate)
	if err != nil {
		return domain.ChannelMessageStats{}, fmt.Errorf("query channel message stats reactions: %w", err)
	}
	for reactionRows.Next() {
		var date, count int
		var reactionType, reactionValue string
		if err := reactionRows.Scan(&date, &reactionType, &reactionValue, &count); err != nil {
			reactionRows.Close()
			return domain.ChannelMessageStats{}, err
		}
		reaction, ok := domain.MessageReactionFromValue(domain.MessageReactionType(reactionType), reactionValue)
		if !ok {
			reactionRows.Close()
			return domain.ChannelMessageStats{}, fmt.Errorf("invalid persisted message stats reaction %q/%q", reactionType, reactionValue)
		}
		if i, ok := dayIndex[date]; ok {
			days[i].Reactions += count
			days[i].ByReaction = append(days[i].ByReaction, domain.StatsReactionCount{Reaction: reaction, Count: count})
		}
	}
	if err := reactionRows.Err(); err != nil {
		reactionRows.Close()
		return domain.ChannelMessageStats{}, err
	}
	reactionRows.Close()
	sortPGStatsReactions(days)
	return domain.ChannelMessageStats{Channel: channel, Message: message, Period: req.Period, Days: days}, nil
}

func (s *ChannelStore) ListChannelMessagePublicForwards(ctx context.Context, req domain.ChannelMessagePublicForwardListRequest) (domain.ChannelMessagePublicForwardList, error) {
	if req.ViewerUserID == 0 || req.ChannelID == 0 || req.MessageID <= 0 ||
		req.MessageID > domain.MaxMessageBoxID || req.Limit <= 0 || req.Limit > domain.MaxChannelMessagePublicForwards {
		return domain.ChannelMessagePublicForwardList{}, domain.ErrChannelInvalid
	}
	cursor, err := domain.ParseChannelMessagePublicForwardCursor(req.Offset)
	if err != nil {
		return domain.ChannelMessagePublicForwardList{}, err
	}
	_, member, err := s.getChannelForMember(ctx, s.db, req.ViewerUserID, req.ChannelID)
	if err != nil {
		return domain.ChannelMessagePublicForwardList{}, err
	}
	if member.Role != domain.ChannelRoleCreator && member.Role != domain.ChannelRoleAdmin {
		return domain.ChannelMessagePublicForwardList{}, domain.ErrChannelAdminRequired
	}
	source, err := s.getChannelMessage(ctx, s.db, req.ChannelID, req.MessageID)
	if err != nil || source.Deleted {
		return domain.ChannelMessagePublicForwardList{}, domain.ErrMessageIDInvalid
	}

	where := `
NOT deleted
AND fwd_from #>> '{From,Type}' = $1
AND fwd_from #>> '{From,ID}' = $2
AND fwd_from #>> '{ChannelPost}' = $3
AND EXISTS (
  SELECT 1 FROM channels c
  WHERE c.id = channel_messages.channel_id
    AND NOT c.deleted
    AND (c.broadcast OR c.megagroup)
    AND btrim(COALESCE(c.username, '')) <> ''
)`
	args := []any{string(domain.PeerTypeChannel), strconv.FormatInt(req.ChannelID, 10), strconv.Itoa(req.MessageID)}
	var count int
	if err := s.db.QueryRow(ctx, `SELECT count(*)::int FROM channel_messages WHERE `+where, args...).Scan(&count); err != nil {
		return domain.ChannelMessagePublicForwardList{}, fmt.Errorf("count channel message public forwards: %w", err)
	}
	cursorClause := ""
	if cursor.Date != 0 {
		args = append(args, cursor.Date, cursor.ChannelID, cursor.MessageID)
		cursorClause = fmt.Sprintf(`
AND (
  message_date < $%d
  OR (message_date = $%d AND (
    channel_id > $%d
    OR (channel_id = $%d AND id < $%d)
  ))
)`, len(args)-2, len(args)-2, len(args)-1, len(args)-1, len(args))
	}
	args = append(args, req.Limit+1)
	rows, err := s.db.Query(ctx, `
SELECT `+channelMessageColumns+`
FROM channel_messages
WHERE `+where+cursorClause+`
ORDER BY message_date DESC, channel_id ASC, id DESC
LIMIT $`+strconv.Itoa(len(args)), args...)
	if err != nil {
		return domain.ChannelMessagePublicForwardList{}, fmt.Errorf("list channel message public forwards: %w", err)
	}
	defer rows.Close()
	messages := make([]domain.ChannelMessage, 0, req.Limit+1)
	for rows.Next() {
		message, err := scanChannelMessage(rows)
		if err != nil {
			return domain.ChannelMessagePublicForwardList{}, err
		}
		messages = append(messages, message)
	}
	if err := rows.Err(); err != nil {
		return domain.ChannelMessagePublicForwardList{}, err
	}
	next := ""
	if len(messages) > req.Limit {
		messages = messages[:req.Limit]
		next = domain.FormatChannelMessagePublicForwardCursor(messages[len(messages)-1])
	}
	return domain.ChannelMessagePublicForwardList{Count: count, Messages: messages, NextOffset: next}, nil
}

func newPGStatsDays(period domain.StatsPeriod) ([]domain.ChannelStatsDay, map[int]int) {
	start, end := pgStatsDay(period.MinDate), pgStatsDay(period.MaxDate-1)
	days := make([]domain.ChannelStatsDay, 0, (end-start)/86400+1)
	index := make(map[int]int)
	for date := start; date <= end; date += 86400 {
		index[date] = len(days)
		days = append(days, domain.ChannelStatsDay{Date: date})
	}
	return days, index
}

func pgStatsDay(date int) int {
	if date <= 0 {
		return 0
	}
	return date - date%86400
}

func pgStatsAverage(current int64, currentCount int, previous int64, previousCount int) domain.StatsValueAndPrev {
	var out domain.StatsValueAndPrev
	if currentCount > 0 {
		out.Current = float64(current) / float64(currentCount)
	}
	if previousCount > 0 {
		out.Previous = float64(previous) / float64(previousCount)
	}
	return out
}

func addPGStatsReaction(day *domain.ChannelStatsDay, reaction domain.MessageReaction, count int) {
	addPGStatsReactionList(&day.ByReaction, reaction, count)
}

func addPGStatsReactionList(list *[]domain.StatsReactionCount, reaction domain.MessageReaction, count int) {
	key := reaction.Key()
	for i := range *list {
		if (*list)[i].Reaction.Key() == key {
			(*list)[i].Count += count
			return
		}
	}
	*list = append(*list, domain.StatsReactionCount{Reaction: reaction, Count: count})
}

func addPGStatsMessageKind(day *domain.ChannelStatsDay, kind string) {
	addPGStatsMessageKindCount(day, kind, 1)
}

func addPGStatsMessageKindCount(day *domain.ChannelStatsDay, kind string, count int) {
	if count <= 0 {
		return
	}
	for i := range day.MessageKinds {
		if day.MessageKinds[i].Kind == kind {
			day.MessageKinds[i].Count += count
			return
		}
	}
	day.MessageKinds = append(day.MessageKinds, domain.StatsMessageKindCount{Kind: kind, Count: count})
}

func sortPGStatsReactions(days []domain.ChannelStatsDay) {
	for i := range days {
		sort.Slice(days[i].ByReaction, func(a, b int) bool {
			return days[i].ByReaction[a].Reaction.Key() < days[i].ByReaction[b].Reaction.Key()
		})
		sort.Slice(days[i].StoryByReaction, func(a, b int) bool {
			return days[i].StoryByReaction[a].Reaction.Key() < days[i].StoryByReaction[b].Reaction.Key()
		})
	}
}
