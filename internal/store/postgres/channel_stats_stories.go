package postgres

import (
	"context"
	"fmt"

	"telesrv/internal/domain"
)

// populatePGChannelStoryStats derives broadcast story metrics, daily story
// interaction buckets, and recent story counters from the existing stories,
// story_views, public repost stories, and public message story forwards.
func (s *ChannelStore) populatePGChannelStoryStats(
	ctx context.Context,
	req domain.ChannelStatsRequest,
	channel domain.Channel,
	days []domain.ChannelStatsDay,
	dayIndex map[int]int,
	stats *domain.ChannelStats,
	skipDayBuckets bool,
) error {
	previousMin := req.Period.PreviousMinDate()
	var currentStories, previousStories, currentViews, previousViews, currentReactions, previousReactions int
	if err := s.db.QueryRow(ctx, `
SELECT
  count(DISTINCT s.story_id) FILTER (WHERE s.date >= $2)::int,
  count(DISTINCT s.story_id) FILTER (WHERE s.date < $2)::int,
  count(v.viewer_user_id) FILTER (WHERE s.date >= $2)::int,
  count(v.viewer_user_id) FILTER (WHERE s.date < $2)::int,
  count(v.viewer_user_id) FILTER (WHERE s.date >= $2 AND v.reaction <> '{}'::jsonb AND v.reaction <> 'null'::jsonb)::int,
  count(v.viewer_user_id) FILTER (WHERE s.date < $2 AND v.reaction <> '{}'::jsonb AND v.reaction <> 'null'::jsonb)::int
FROM stories s
LEFT JOIN story_views v
  ON v.owner_peer_type = s.owner_peer_type
 AND v.owner_peer_id = s.owner_peer_id
 AND v.story_id = s.story_id
WHERE s.owner_peer_type = 'channel'
  AND s.owner_peer_id = $1
  AND NOT s.deleted
  AND s.date >= $3 AND s.date < $4`, req.ChannelID, req.Period.MinDate, previousMin, req.Period.MaxDate).Scan(
		&currentStories, &previousStories, &currentViews, &previousViews, &currentReactions, &previousReactions,
	); err != nil {
		return fmt.Errorf("query channel stats story cohort: %w", err)
	}

	var currentRepostShares, previousRepostShares int
	if err := s.db.QueryRow(ctx, `
SELECT
  count(*) FILTER (WHERE src.date >= $2)::int,
  count(*) FILTER (WHERE src.date < $2)::int
FROM stories r
JOIN stories src
  ON src.owner_peer_type = 'channel'
 AND src.owner_peer_id = $1
 AND NOT src.deleted
 AND src.story_id = CASE WHEN COALESCE(r.fwd_from->>'StoryID', '') ~ '^[0-9]+$' THEN (r.fwd_from->>'StoryID')::int ELSE 0 END
WHERE NOT r.deleted
  AND r.public
  AND COALESCE(r.fwd_from->>'StoryID', '') ~ '^[0-9]+$'
  AND `+storyForwardSourceTypeSQL("r")+` = 'channel'
  AND `+storyForwardSourceIDSQL("r")+` = $1
  AND src.date >= $3 AND src.date < $4`, req.ChannelID, req.Period.MinDate, previousMin, req.Period.MaxDate).Scan(
		&currentRepostShares, &previousRepostShares,
	); err != nil {
		return fmt.Errorf("query channel stats story repost shares: %w", err)
	}

	var currentMessageShares, previousMessageShares int
	if err := s.db.QueryRow(ctx, `
SELECT
  count(*) FILTER (WHERE src.date >= $2)::int,
  count(*) FILTER (WHERE src.date < $2)::int
FROM channel_messages m
JOIN channels dest
  ON dest.id = m.channel_id
 AND NOT dest.deleted
 AND (dest.broadcast OR dest.megagroup)
 AND btrim(COALESCE(dest.username, '')) <> ''
JOIN stories src
  ON src.owner_peer_type = 'channel'
 AND src.owner_peer_id = $1
 AND NOT src.deleted
 AND m.media #>> '{story,id}' = src.story_id::text
WHERE NOT m.deleted
  AND m.media->>'kind' = 'story'
  AND m.media #>> '{story,peer,Type}' = 'channel'
  AND m.media #>> '{story,peer,ID}' = $1::text
  AND src.date >= $3 AND src.date < $4`, req.ChannelID, req.Period.MinDate, previousMin, req.Period.MaxDate).Scan(
		&currentMessageShares, &previousMessageShares,
	); err != nil {
		return fmt.Errorf("query channel stats story message shares: %w", err)
	}

	stats.ViewsPerStory = pgStatsAverage(int64(currentViews), currentStories, int64(previousViews), previousStories)
	stats.ReactionsPerStory = pgStatsAverage(int64(currentReactions), currentStories, int64(previousReactions), previousStories)
	stats.SharesPerStory = pgStatsAverage(
		int64(currentRepostShares+currentMessageShares), currentStories,
		int64(previousRepostShares+previousMessageShares), previousStories,
	)

	if !skipDayBuckets {
		viewRows, err := s.db.Query(ctx, `
SELECT (v.date / 86400) * 86400 AS day, count(*)::int
FROM story_views v
JOIN stories s
  ON s.owner_peer_type = v.owner_peer_type
 AND s.owner_peer_id = v.owner_peer_id
 AND s.story_id = v.story_id
 AND NOT s.deleted
WHERE v.owner_peer_type = 'channel' AND v.owner_peer_id = $1
  AND v.date >= $2 AND v.date < $3
GROUP BY day`, req.ChannelID, req.Period.MinDate, req.Period.MaxDate)
		if err != nil {
			return fmt.Errorf("query channel stats story view days: %w", err)
		}
		for viewRows.Next() {
			var date, views int
			if err := viewRows.Scan(&date, &views); err != nil {
				viewRows.Close()
				return err
			}
			if i, ok := dayIndex[date]; ok {
				days[i].StoryViews = views
			}
		}
		if err := viewRows.Err(); err != nil {
			viewRows.Close()
			return err
		}
		viewRows.Close()

		reactionRows, err := s.db.Query(ctx, `
SELECT ((CASE WHEN v.reaction_date > 0 THEN v.reaction_date ELSE v.date END) / 86400) * 86400 AS day, COALESCE(v.reaction::text, '{}')::text, count(*)::int
FROM story_views v
JOIN stories s
  ON s.owner_peer_type = v.owner_peer_type
 AND s.owner_peer_id = v.owner_peer_id
 AND s.story_id = v.story_id
 AND NOT s.deleted
WHERE v.owner_peer_type = 'channel' AND v.owner_peer_id = $1
  AND (CASE WHEN v.reaction_date > 0 THEN v.reaction_date ELSE v.date END) >= $2
  AND (CASE WHEN v.reaction_date > 0 THEN v.reaction_date ELSE v.date END) < $3
  AND v.reaction <> '{}'::jsonb AND v.reaction <> 'null'::jsonb
GROUP BY day, v.reaction::text`, req.ChannelID, req.Period.MinDate, req.Period.MaxDate)
		if err != nil {
			return fmt.Errorf("query channel stats story reaction days: %w", err)
		}
		for reactionRows.Next() {
			var date, count int
			var raw string
			if err := reactionRows.Scan(&date, &raw, &count); err != nil {
				reactionRows.Close()
				return err
			}
			reaction, err := decodeStoryReaction(raw)
			if err != nil {
				reactionRows.Close()
				return fmt.Errorf("decode channel stats story reaction: %w", err)
			}
			if reaction == nil {
				continue
			}
			if i, ok := dayIndex[date]; ok {
				days[i].StoryReactions += count
				addPGStatsReactionList(&days[i].StoryByReaction, *reaction, count)
			}
		}
		if err := reactionRows.Err(); err != nil {
			reactionRows.Close()
			return err
		}
		reactionRows.Close()

		repostShareRows, err := s.db.Query(ctx, `
SELECT (r.date / 86400) * 86400 AS day, count(*)::int
FROM stories r
JOIN stories src
  ON src.owner_peer_type = 'channel'
 AND src.owner_peer_id = $1
 AND NOT src.deleted
 AND src.story_id = CASE WHEN COALESCE(r.fwd_from->>'StoryID', '') ~ '^[0-9]+$' THEN (r.fwd_from->>'StoryID')::int ELSE 0 END
WHERE NOT r.deleted
  AND r.public
  AND COALESCE(r.fwd_from->>'StoryID', '') ~ '^[0-9]+$'
  AND `+storyForwardSourceTypeSQL("r")+` = 'channel'
  AND `+storyForwardSourceIDSQL("r")+` = $1
  AND r.date >= $2 AND r.date < $3
GROUP BY day`, req.ChannelID, req.Period.MinDate, req.Period.MaxDate)
		if err != nil {
			return fmt.Errorf("query channel stats story repost share days: %w", err)
		}
		for repostShareRows.Next() {
			var date, shares int
			if err := repostShareRows.Scan(&date, &shares); err != nil {
				repostShareRows.Close()
				return err
			}
			if i, ok := dayIndex[date]; ok {
				days[i].StoryShares += shares
			}
		}
		if err := repostShareRows.Err(); err != nil {
			repostShareRows.Close()
			return err
		}
		repostShareRows.Close()

		messageShareRows, err := s.db.Query(ctx, `
SELECT (m.message_date / 86400) * 86400 AS day, count(*)::int
FROM channel_messages m
JOIN channels dest
  ON dest.id = m.channel_id
 AND NOT dest.deleted
 AND (dest.broadcast OR dest.megagroup)
 AND btrim(COALESCE(dest.username, '')) <> ''
JOIN stories src
  ON src.owner_peer_type = 'channel'
  AND src.owner_peer_id = $1
  AND NOT src.deleted
  AND m.media #>> '{story,id}' = src.story_id::text
WHERE NOT m.deleted
  AND m.media->>'kind' = 'story'
  AND m.media #>> '{story,peer,Type}' = 'channel'
  AND m.media #>> '{story,peer,ID}' = $1::text
  AND m.message_date >= $2 AND m.message_date < $3
GROUP BY day`, req.ChannelID, req.Period.MinDate, req.Period.MaxDate)
		if err != nil {
			return fmt.Errorf("query channel stats story message share days: %w", err)
		}
		for messageShareRows.Next() {
			var date, shares int
			if err := messageShareRows.Scan(&date, &shares); err != nil {
				messageShareRows.Close()
				return err
			}
			if i, ok := dayIndex[date]; ok {
				days[i].StoryShares += shares
			}
		}
		if err := messageShareRows.Err(); err != nil {
			messageShareRows.Close()
			return err
		}
		messageShareRows.Close()
	}

	recentRows, err := s.db.Query(ctx, `
SELECT s.story_id, s.date,
       (SELECT count(*)::int FROM story_views v
         WHERE v.owner_peer_type = s.owner_peer_type AND v.owner_peer_id = s.owner_peer_id AND v.story_id = s.story_id),
       (SELECT count(*)::int FROM story_views v
         WHERE v.owner_peer_type = s.owner_peer_type AND v.owner_peer_id = s.owner_peer_id AND v.story_id = s.story_id
           AND v.reaction <> '{}'::jsonb AND v.reaction <> 'null'::jsonb),
       (SELECT count(*)::int FROM stories r
         WHERE NOT r.deleted AND r.public
           AND COALESCE(r.fwd_from->>'StoryID', '') ~ '^[0-9]+$'
           AND CASE WHEN COALESCE(r.fwd_from->>'StoryID', '') ~ '^[0-9]+$' THEN (r.fwd_from->>'StoryID')::int ELSE 0 END = s.story_id
           AND `+storyForwardSourceTypeSQL("r")+` = 'channel'
           AND `+storyForwardSourceIDSQL("r")+` = s.owner_peer_id)
       + (SELECT count(*)::int FROM channel_messages m
           JOIN channels dest ON dest.id = m.channel_id AND NOT dest.deleted
             AND (dest.broadcast OR dest.megagroup) AND btrim(COALESCE(dest.username, '')) <> ''
           WHERE NOT m.deleted AND m.media->>'kind' = 'story'
             AND m.media #>> '{story,peer,Type}' = 'channel'
             AND m.media #>> '{story,peer,ID}' = s.owner_peer_id::text
             AND m.media #>> '{story,id}' = s.story_id::text)
FROM stories s
WHERE s.owner_peer_type = 'channel' AND s.owner_peer_id = $1 AND NOT s.deleted
ORDER BY s.date DESC, s.story_id DESC
LIMIT $2`, req.ChannelID, domain.MaxChannelStatsRecentPosts)
	if err != nil {
		return fmt.Errorf("query channel stats recent stories: %w", err)
	}
	for recentRows.Next() {
		var item domain.ChannelStatsRecentStory
		if err := recentRows.Scan(&item.StoryID, &item.Date, &item.Views, &item.Reactions, &item.Forwards); err != nil {
			recentRows.Close()
			return err
		}
		stats.RecentStories = append(stats.RecentStories, item)
	}
	if err := recentRows.Err(); err != nil {
		recentRows.Close()
		return err
	}
	recentRows.Close()
	return nil
}
