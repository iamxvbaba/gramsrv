package memory

import (
	"context"
	"sort"

	"telesrv/internal/domain"
)

// GetStoryStats builds event-time story view/share/reaction buckets from the
// existing stories and story_views rows, using the preserved view date for
// views and the separately persisted reaction date for reactions.
func (s *StoryStore) GetStoryStats(_ context.Context, req domain.StoryStatsRequest) (domain.StoryStats, error) {
	if req.Owner.Type != domain.PeerTypeUser && req.Owner.Type != domain.PeerTypeChannel {
		return domain.StoryStats{}, domain.ErrStoryPeerInvalid
	}
	if req.StoryID <= 0 || req.StoryID > domain.MaxStoryID || !req.Period.Valid() {
		return domain.StoryStats{}, domain.ErrStoryIDInvalid
	}
	days, dayIndex := newMemoryStatsDays(req.Period)
	s.mu.RLock()
	story, ok := s.stories[keyForStory(req.Owner, req.StoryID)]
	if !ok || story.Deleted {
		s.mu.RUnlock()
		return domain.StoryStats{}, domain.ErrStoryNotFound
	}
	storySnapshot := cloneStory(story)
	hasViewRows := false
	for key, view := range s.views {
		if key.peerType != req.Owner.Type || key.peerID != req.Owner.ID || key.storyID != req.StoryID {
			continue
		}
		hasViewRows = true
		if view.Date >= req.Period.MinDate && view.Date < req.Period.MaxDate {
			if i, ok := dayIndex[memoryStatsDay(view.Date)]; ok {
				days[i].Views++
			}
		}
		if view.Reaction != nil {
			reactionDate := view.ReactionEventDate()
			if reactionDate >= req.Period.MinDate && reactionDate < req.Period.MaxDate {
				if i, ok := dayIndex[memoryStatsDay(reactionDate)]; ok {
					days[i].Reactions++
					addMemoryStatsReaction(&days[i], *view.Reaction)
				}
			}
		}
	}
	if !hasViewRows && storySnapshot.Views.ViewsCount > 0 &&
		storySnapshot.Date >= req.Period.MinDate && storySnapshot.Date < req.Period.MaxDate {
		if i, ok := dayIndex[memoryStatsDay(storySnapshot.Date)]; ok {
			days[i].Views += storySnapshot.Views.ViewsCount
			reactionTotal := storySnapshot.Views.ReactionsCount
			listed := 0
			for _, item := range storySnapshot.Views.Reactions {
				listed += item.Count
				days[i].Reactions += item.Count
				for count := 0; count < item.Count; count++ {
					addMemoryStatsReaction(&days[i], item.Reaction)
				}
			}
			if reactionTotal > listed {
				days[i].Reactions += reactionTotal - listed
			} else if reactionTotal == 0 && listed > 0 {
				days[i].Reactions += listed
			}
		}
	}
	for _, repost := range s.stories {
		if !s.storyCountsAsPublicRepostLocked(repost, req.Owner, req.StoryID, req.ViewerUserID) {
			continue
		}
		if repost.Date < req.Period.MinDate || repost.Date >= req.Period.MaxDate {
			continue
		}
		if i, ok := dayIndex[memoryStatsDay(repost.Date)]; ok {
			days[i].Shares++
		}
	}
	s.mu.RUnlock()

	if s.channels != nil {
		s.channels.mu.RLock()
		for channelID, channel := range s.channels.channels {
			if !memoryStatsPublicChannel(channel) {
				continue
			}
			for _, msg := range s.channels.messages[channelID] {
				if !messageSharesStory(msg, req.Owner, req.StoryID) {
					continue
				}
				if msg.Date < req.Period.MinDate || msg.Date >= req.Period.MaxDate {
					continue
				}
				if i, ok := dayIndex[memoryStatsDay(msg.Date)]; ok {
					days[i].Shares++
				}
			}
		}
		s.channels.mu.RUnlock()
	}
	for i := range days {
		sort.Slice(days[i].ByReaction, func(a, b int) bool {
			return days[i].ByReaction[a].Reaction.Key() < days[i].ByReaction[b].Reaction.Key()
		})
	}
	return domain.StoryStats{
		Owner: req.Owner, StoryID: req.StoryID, Story: storySnapshot, Period: req.Period, Days: days,
	}, nil
}

// GetChannelStoryStats returns channel-owned story metrics and daily
// interaction buckets from the memory StoryStore. Public message story
// forwards are included when the StoryStore has an attached ChannelStore.
func (s *StoryStore) GetChannelStoryStats(_ context.Context, req domain.ChannelStoryStatsRequest) (domain.ChannelStoryStats, error) {
	if req.Owner.Type != domain.PeerTypeChannel || req.Owner.ID <= 0 || !req.Period.Valid() {
		return domain.ChannelStoryStats{}, domain.ErrStoryPeerInvalid
	}
	days, dayIndex := newMemoryStatsDays(req.Period)
	shares := make([]memoryStatsShareEvent, 0)
	if s.channels != nil {
		s.channels.mu.RLock()
		for channelID, channel := range s.channels.channels {
			if !memoryStatsPublicChannel(channel) {
				continue
			}
			for _, msg := range s.channels.messages[channelID] {
				if msg.Deleted || msg.Media == nil || msg.Media.Kind != domain.MessageMediaKindStory ||
					msg.Media.Story == nil || msg.Media.Story.Peer != req.Owner || msg.Media.Story.ID <= 0 {
					continue
				}
				shares = append(shares, memoryStatsShareEvent{sourceID: msg.Media.Story.ID, eventDate: msg.Date})
			}
		}
		s.channels.mu.RUnlock()
	}
	prevMin := req.Period.PreviousMinDate()
	s.mu.RLock()
	storiesByID := make(map[int]domain.Story)
	for key, story := range s.stories {
		if key.peerType != domain.PeerTypeChannel || key.peerID != req.Owner.ID || story.Owner != req.Owner || story.Deleted {
			continue
		}
		storiesByID[story.ID] = story
	}
	currentStoryIDs := make(map[int]struct{})
	previousStoryIDs := make(map[int]struct{})
	for id, story := range storiesByID {
		if story.Date >= req.Period.MinDate && story.Date < req.Period.MaxDate {
			currentStoryIDs[id] = struct{}{}
		} else if story.Date >= prevMin && story.Date < req.Period.MinDate {
			previousStoryIDs[id] = struct{}{}
		}
	}
	currentViews, previousViews, currentReactions, previousReactions := 0, 0, 0, 0
	recentViews := make(map[int]int)
	recentReactions := make(map[int]int)
	seenViewStories := make(map[int]bool)
	for key, view := range s.views {
		if key.peerType != domain.PeerTypeChannel || key.peerID != req.Owner.ID {
			continue
		}
		if _, exists := storiesByID[key.storyID]; !exists {
			continue
		}
		seenViewStories[key.storyID] = true
		recentViews[key.storyID]++
		if view.Reaction != nil {
			recentReactions[key.storyID]++
		}
		if _, ok := currentStoryIDs[key.storyID]; ok {
			currentViews++
			if view.Reaction != nil {
				currentReactions++
			}
		} else if _, ok := previousStoryIDs[key.storyID]; ok {
			previousViews++
			if view.Reaction != nil {
				previousReactions++
			}
		}
		if view.Date >= req.Period.MinDate && view.Date < req.Period.MaxDate {
			if i, ok := dayIndex[memoryStatsDay(view.Date)]; ok {
				days[i].StoryViews++
			}
		}
		if view.Reaction != nil {
			reactionDate := view.ReactionEventDate()
			if reactionDate >= req.Period.MinDate && reactionDate < req.Period.MaxDate {
				if i, ok := dayIndex[memoryStatsDay(reactionDate)]; ok {
					days[i].StoryReactions++
					addMemoryStatsReactionList(&days[i].StoryByReaction, *view.Reaction)
				}
			}
		}
	}
	for id, story := range storiesByID {
		if seenViewStories[id] || story.Views.ViewsCount <= 0 {
			continue
		}
		recentViews[id] += story.Views.ViewsCount
		reactionTotal := story.Views.ReactionsCount
		if reactionTotal == 0 {
			for _, item := range story.Views.Reactions {
				reactionTotal += item.Count
			}
		}
		recentReactions[id] += reactionTotal
		if _, ok := currentStoryIDs[id]; ok {
			currentViews += story.Views.ViewsCount
			currentReactions += reactionTotal
		} else if _, ok := previousStoryIDs[id]; ok {
			previousViews += story.Views.ViewsCount
			previousReactions += reactionTotal
		}
		if story.Date >= req.Period.MinDate && story.Date < req.Period.MaxDate {
			if i, ok := dayIndex[memoryStatsDay(story.Date)]; ok {
				days[i].StoryViews += story.Views.ViewsCount
				if story.Views.ReactionsCount > 0 {
					days[i].StoryReactions += story.Views.ReactionsCount
				} else if reactionTotal > 0 {
					days[i].StoryReactions += reactionTotal
				}
				for _, item := range story.Views.Reactions {
					for count := 0; count < item.Count; count++ {
						addMemoryStatsReactionList(&days[i].StoryByReaction, item.Reaction)
					}
				}
			}
		}
	}
	recentForwards := make(map[int]int)
	currentShares, previousShares := 0, 0
	for _, repost := range s.stories {
		if repost.Deleted || !repost.Public || repost.Forward == nil {
			continue
		}
		if storyForwardSourcePeer(repost.Forward) != req.Owner {
			continue
		}
		if _, exists := storiesByID[repost.Forward.StoryID]; !exists {
			continue
		}
		recentForwards[repost.Forward.StoryID]++
		if _, ok := currentStoryIDs[repost.Forward.StoryID]; ok {
			currentShares++
		} else if _, ok := previousStoryIDs[repost.Forward.StoryID]; ok {
			previousShares++
		}
		if repost.Date >= req.Period.MinDate && repost.Date < req.Period.MaxDate {
			if i, ok := dayIndex[memoryStatsDay(repost.Date)]; ok {
				days[i].StoryShares++
			}
		}
	}
	for _, share := range shares {
		if _, exists := storiesByID[share.sourceID]; !exists {
			continue
		}
		recentForwards[share.sourceID]++
		if _, ok := currentStoryIDs[share.sourceID]; ok {
			currentShares++
		} else if _, ok := previousStoryIDs[share.sourceID]; ok {
			previousShares++
		}
		if share.eventDate >= req.Period.MinDate && share.eventDate < req.Period.MaxDate {
			if i, ok := dayIndex[memoryStatsDay(share.eventDate)]; ok {
				days[i].StoryShares++
			}
		}
	}
	recent := make([]domain.Story, 0, len(storiesByID))
	for _, story := range storiesByID {
		recent = append(recent, story)
	}
	sort.Slice(recent, func(i, j int) bool {
		if recent[i].Date != recent[j].Date {
			return recent[i].Date > recent[j].Date
		}
		return recent[i].ID > recent[j].ID
	})
	stats := domain.ChannelStoryStats{
		ViewsPerStory:     memoryStatsAverage(currentViews, len(currentStoryIDs), previousViews, len(previousStoryIDs)),
		ReactionsPerStory: memoryStatsAverage(currentReactions, len(currentStoryIDs), previousReactions, len(previousStoryIDs)),
		SharesPerStory:    memoryStatsAverage(currentShares, len(currentStoryIDs), previousShares, len(previousStoryIDs)),
		Days:              days,
	}
	for i, story := range recent {
		if i >= domain.MaxChannelStatsRecentPosts {
			break
		}
		stats.RecentStories = append(stats.RecentStories, domain.ChannelStatsRecentStory{
			StoryID: story.ID, Date: story.Date,
			Views: recentViews[story.ID], Forwards: recentForwards[story.ID], Reactions: recentReactions[story.ID],
		})
	}
	s.mu.RUnlock()
	for i := range days {
		sort.Slice(days[i].StoryByReaction, func(a, b int) bool {
			return days[i].StoryByReaction[a].Reaction.Key() < days[i].StoryByReaction[b].Reaction.Key()
		})
	}
	return stats, nil
}
