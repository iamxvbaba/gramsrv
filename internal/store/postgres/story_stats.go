package postgres

import (
	"context"
	"fmt"
	"sort"
	"strconv"

	"telesrv/internal/domain"
)

// GetStoryStats builds event-time story view/share/reaction buckets from the
// existing stories and story_views rows, using the preserved view date for
// views and the separately persisted reaction_date for reactions.
func (s *StoryStore) GetStoryStats(ctx context.Context, req domain.StoryStatsRequest) (domain.StoryStats, error) {
	if err := validatePGStoryPeer(req.Owner); err != nil {
		return domain.StoryStats{}, err
	}
	if req.StoryID <= 0 || req.StoryID > domain.MaxStoryID || !req.Period.Valid() {
		return domain.StoryStats{}, domain.ErrStoryIDInvalid
	}
	story, err := s.getOwnerStory(ctx, req.Owner, req.StoryID)
	if err != nil {
		return domain.StoryStats{}, err
	}
	days, dayIndex := newPGStatsDays(req.Period)
	ownerType := string(req.Owner.Type)
	ownerID := strconv.FormatInt(req.Owner.ID, 10)
	storyID := strconv.Itoa(req.StoryID)

	viewRows, err := s.db.Query(ctx, `
SELECT (date / 86400) * 86400 AS day, count(*)::int
FROM story_views
WHERE owner_peer_type = $1 AND owner_peer_id = $2 AND story_id = $3
  AND date >= $4 AND date < $5
GROUP BY day
ORDER BY day`, ownerType, req.Owner.ID, int32(req.StoryID), req.Period.MinDate, req.Period.MaxDate)
	if err != nil {
		return domain.StoryStats{}, fmt.Errorf("query story stats views: %w", err)
	}
	for viewRows.Next() {
		var date, views int
		if err := viewRows.Scan(&date, &views); err != nil {
			viewRows.Close()
			return domain.StoryStats{}, fmt.Errorf("scan story stats view day: %w", err)
		}
		if i, ok := dayIndex[date]; ok {
			days[i].Views = views
		}
	}
	if err := viewRows.Err(); err != nil {
		viewRows.Close()
		return domain.StoryStats{}, fmt.Errorf("iterate story stats views: %w", err)
	}
	viewRows.Close()

	reactionRows, err := s.db.Query(ctx, `
SELECT ((CASE WHEN reaction_date > 0 THEN reaction_date ELSE date END) / 86400) * 86400 AS day, COALESCE(reaction::text, '{}')::text, count(*)::int
FROM story_views
WHERE owner_peer_type = $1 AND owner_peer_id = $2 AND story_id = $3
  AND (CASE WHEN reaction_date > 0 THEN reaction_date ELSE date END) >= $4
  AND (CASE WHEN reaction_date > 0 THEN reaction_date ELSE date END) < $5
  AND reaction <> '{}'::jsonb AND reaction <> 'null'::jsonb
GROUP BY day, reaction::text
ORDER BY day, reaction::text`, ownerType, req.Owner.ID, int32(req.StoryID), req.Period.MinDate, req.Period.MaxDate)
	if err != nil {
		return domain.StoryStats{}, fmt.Errorf("query story stats reactions: %w", err)
	}
	for reactionRows.Next() {
		var date, count int
		var raw string
		if err := reactionRows.Scan(&date, &raw, &count); err != nil {
			reactionRows.Close()
			return domain.StoryStats{}, fmt.Errorf("scan story stats reaction day: %w", err)
		}
		reaction, err := decodeStoryReaction(raw)
		if err != nil {
			reactionRows.Close()
			return domain.StoryStats{}, fmt.Errorf("decode story stats reaction: %w", err)
		}
		if reaction == nil {
			continue
		}
		if i, ok := dayIndex[date]; ok {
			days[i].Reactions += count
			addPGStatsReaction(&days[i], *reaction, count)
		}
	}
	if err := reactionRows.Err(); err != nil {
		reactionRows.Close()
		return domain.StoryStats{}, fmt.Errorf("iterate story stats reactions: %w", err)
	}
	reactionRows.Close()

	repostRows, err := s.db.Query(ctx, `
SELECT (r.date / 86400) * 86400 AS day, count(*)::int
FROM stories r
JOIN stories src
  ON src.owner_peer_type = $1
 AND src.owner_peer_id = $2
 AND src.story_id = CASE WHEN COALESCE(r.fwd_from->>'StoryID', '') ~ '^[0-9]+$' THEN (r.fwd_from->>'StoryID')::int ELSE 0 END
 AND NOT src.deleted
WHERE NOT r.deleted
  AND r.public
  AND COALESCE(r.fwd_from->>'StoryID', '') ~ '^[0-9]+$'
  AND `+storyForwardSourceTypeSQL("r")+` = $1
  AND `+storyForwardSourceIDSQL("r")+` = $2
  AND r.date >= $3 AND r.date < $4
GROUP BY day
ORDER BY day`, ownerType, req.Owner.ID, req.Period.MinDate, req.Period.MaxDate)
	if err != nil {
		return domain.StoryStats{}, fmt.Errorf("query story stats repost shares: %w", err)
	}
	for repostRows.Next() {
		var date, shares int
		if err := repostRows.Scan(&date, &shares); err != nil {
			repostRows.Close()
			return domain.StoryStats{}, fmt.Errorf("scan story stats repost shares: %w", err)
		}
		if i, ok := dayIndex[date]; ok {
			days[i].Shares += shares
		}
	}
	if err := repostRows.Err(); err != nil {
		repostRows.Close()
		return domain.StoryStats{}, fmt.Errorf("iterate story stats repost shares: %w", err)
	}
	repostRows.Close()

	messageRows, err := s.db.Query(ctx, `
SELECT (m.message_date / 86400) * 86400 AS day, count(*)::int
FROM channel_messages m
JOIN channels dest
  ON dest.id = m.channel_id
 AND NOT dest.deleted
 AND (dest.broadcast OR dest.megagroup)
 AND btrim(COALESCE(dest.username, '')) <> ''
WHERE NOT m.deleted
  AND m.media->>'kind' = 'story'
  AND m.media #>> '{story,peer,Type}' = $1
  AND m.media #>> '{story,peer,ID}' = $2
  AND m.media #>> '{story,id}' = $3
  AND m.message_date >= $4 AND m.message_date < $5
GROUP BY day
ORDER BY day`, ownerType, ownerID, storyID, req.Period.MinDate, req.Period.MaxDate)
	if err != nil {
		return domain.StoryStats{}, fmt.Errorf("query story stats message shares: %w", err)
	}
	for messageRows.Next() {
		var date, shares int
		if err := messageRows.Scan(&date, &shares); err != nil {
			messageRows.Close()
			return domain.StoryStats{}, fmt.Errorf("scan story stats message shares: %w", err)
		}
		if i, ok := dayIndex[date]; ok {
			days[i].Shares += shares
		}
	}
	if err := messageRows.Err(); err != nil {
		messageRows.Close()
		return domain.StoryStats{}, fmt.Errorf("iterate story stats message shares: %w", err)
	}
	messageRows.Close()

	for i := range days {
		sort.Slice(days[i].ByReaction, func(a, b int) bool {
			return days[i].ByReaction[a].Reaction.Key() < days[i].ByReaction[b].Reaction.Key()
		})
	}
	return domain.StoryStats{
		Owner: req.Owner, StoryID: req.StoryID, Story: story, Period: req.Period, Days: days,
	}, nil
}
