package memory

import (
	"context"
	"sort"
	"strings"
	"unicode/utf8"

	"telesrv/internal/domain"
)

func (s *ChannelStore) GetChannelStats(ctx context.Context, req domain.ChannelStatsRequest) (domain.ChannelStats, error) {
	return s.getChannelStats(ctx, req, true)
}

func (s *ChannelStore) getChannelStats(ctx context.Context, req domain.ChannelStatsRequest, applyRollups bool) (domain.ChannelStats, error) {
	if req.ViewerUserID == 0 || req.ChannelID == 0 || !req.Period.Valid() {
		return domain.ChannelStats{}, domain.ErrChannelInvalid
	}
	s.mu.RLock()
	channel, _, err := s.statsAdminChannelLocked(req.ViewerUserID, req.ChannelID)
	if err != nil {
		s.mu.RUnlock()
		return domain.ChannelStats{}, err
	}
	storyStore := s.storyStore
	notifyStore := s.notifyStore
	userStore := s.userStore

	stats := domain.ChannelStats{Channel: cloneChannel(channel), Period: req.Period}
	days, dayIndex := newMemoryStatsDays(req.Period)
	prevMin := req.Period.PreviousMinDate()
	var currentMessages, previousMessages int
	var currentViews, previousViews int
	currentPosters := make(map[int64]struct{})
	previousPosters := make(map[int64]struct{})
	currentMessageIDs := make(map[int]struct{})
	previousMessageIDs := make(map[int]struct{})
	validMessages := make(map[int]struct{})
	validMessageDates := make(map[int]int)
	top := make(map[int64]struct{ messages, chars int })
	messageHours := make([]int, 24)
	weekdays := make([]int, 7)
	membership := domain.ReplayChannelMembership(s.memberEvents[req.ChannelID], req.Period, days)
	stats.Members = domain.StatsValueAndPrev{Current: float64(membership.Current), Previous: float64(membership.Previous)}
	activeMemberIDs := membership.ActiveUserIDs
	for i := range days {
		days[i].Members = membership.DayMembers[i]
		days[i].NewMembers = membership.DayNew[i]
		days[i].NewSources = membership.DaySources[i]
	}

	for _, msg := range s.messages[req.ChannelID] {
		if msg.Deleted {
			continue
		}
		if msg.Action != nil {
			if msg.Date >= req.Period.MinDate && msg.Date < req.Period.MaxDate {
				if i, ok := dayIndex[memoryStatsDay(msg.Date)]; ok {
					addMemoryStatsMessageKind(&days[i], domain.ChannelStatsMessageKind(msg))
				}
			}
			continue
		}
		validMessages[msg.ID] = struct{}{}
		validMessageDates[msg.ID] = msg.Date
		switch {
		case msg.Date >= req.Period.MinDate && msg.Date < req.Period.MaxDate:
			currentMessages++
			currentViews += msg.ViewsCount
			currentPosters[msg.SenderUserID] = struct{}{}
			currentMessageIDs[msg.ID] = struct{}{}
			if i, ok := dayIndex[memoryStatsDay(msg.Date)]; ok {
				days[i].Messages++
				addMemoryStatsMessageKind(&days[i], domain.ChannelStatsMessageKind(msg))
			}
			messageHours[memoryStatsHour(msg.Date)]++
			weekdays[memoryStatsWeekday(msg.Date)]++
			entry := top[msg.SenderUserID]
			entry.messages++
			entry.chars += utf8.RuneCountInString(msg.Body)
			top[msg.SenderUserID] = entry
		case msg.Date >= prevMin && msg.Date < req.Period.MinDate:
			previousMessages++
			previousViews += msg.ViewsCount
			previousPosters[msg.SenderUserID] = struct{}{}
			previousMessageIDs[msg.ID] = struct{}{}
		}
	}

	currentViewerIDs := make(map[int64]struct{})
	previousViewerIDs := make(map[int64]struct{})
	dayViewerIDs := make(map[int]map[int64]struct{}, len(days))
	viewSourcesByDay := make([]map[domain.ChannelMessageViewSource]int, len(days))
	viewHours := make([]int, 24)
	for messageID, viewers := range s.msgViewers[req.ChannelID] {
		if _, ok := validMessages[messageID]; !ok {
			continue
		}
		for userID, view := range viewers {
			viewedAt := view.Date
			switch {
			case viewedAt >= req.Period.MinDate && viewedAt < req.Period.MaxDate:
				currentViewerIDs[userID] = struct{}{}
				if i, ok := dayIndex[memoryStatsDay(viewedAt)]; ok {
					if dayViewerIDs[i] == nil {
						dayViewerIDs[i] = make(map[int64]struct{})
					}
					dayViewerIDs[i][userID] = struct{}{}
					days[i].Views++
					if viewSourcesByDay[i] == nil {
						viewSourcesByDay[i] = make(map[domain.ChannelMessageViewSource]int)
					}
					viewSourcesByDay[i][domain.NormalizeChannelMessageViewSource(view.Source)]++
				}
				viewHours[memoryStatsHour(viewedAt)]++
			case viewedAt >= prevMin && viewedAt < req.Period.MinDate:
				previousViewerIDs[userID] = struct{}{}
			}
		}
	}

	var currentReactions, previousReactions int
	for messageID, byUser := range s.reactions[req.ChannelID] {
		if _, ok := validMessages[messageID]; !ok {
			continue
		}
		for _, rows := range byUser {
			for _, row := range rows {
				switch {
				case row.Date >= req.Period.MinDate && row.Date < req.Period.MaxDate:
					currentReactions++
					if i, ok := dayIndex[memoryStatsDay(row.Date)]; ok {
						days[i].Reactions++
						addMemoryStatsReaction(&days[i], row.Reaction)
					}
				case row.Date >= prevMin && row.Date < req.Period.MinDate:
					previousReactions++
				}
			}
		}
	}

	shareEvents := make([]memoryStatsShareEvent, 0)
	messageStoryShares := make([]memoryStatsShareEvent, 0)
	channelPeer := domain.Peer{Type: domain.PeerTypeChannel, ID: req.ChannelID}
	for channelID, destination := range s.channels {
		if !memoryStatsPublicChannel(destination) {
			continue
		}
		for _, msg := range s.messages[channelID] {
			if msg.Deleted {
				continue
			}
			if msg.Forward != nil && msg.Forward.From.Type == domain.PeerTypeChannel &&
				msg.Forward.From.ID == req.ChannelID && msg.Forward.ChannelPost > 0 {
				if _, ok := validMessages[msg.Forward.ChannelPost]; ok {
					shareEvents = append(shareEvents, memoryStatsShareEvent{sourceID: msg.Forward.ChannelPost, eventDate: msg.Date})
				}
			}
			if msg.Media != nil && msg.Media.Kind == domain.MessageMediaKindStory && msg.Media.Story != nil &&
				msg.Media.Story.Peer == channelPeer && msg.Media.Story.ID > 0 {
				messageStoryShares = append(messageStoryShares, memoryStatsShareEvent{sourceID: msg.Media.Story.ID, eventDate: msg.Date})
			}
		}
	}
	forwardCounts := make(map[int]int)
	currentShares, previousShares := 0, 0
	for _, event := range shareEvents {
		sourceDate := validMessageDates[event.sourceID]
		if sourceDate >= req.Period.MinDate && sourceDate < req.Period.MaxDate {
			currentShares++
		} else if sourceDate >= prevMin && sourceDate < req.Period.MinDate {
			previousShares++
		}
		forwardCounts[event.sourceID]++
		if event.eventDate >= req.Period.MinDate && event.eventDate < req.Period.MaxDate {
			if i, ok := dayIndex[memoryStatsDay(event.eventDate)]; ok {
				days[i].Shares++
			}
		}
	}

	for i := range days {
		days[i].Viewers = len(dayViewerIDs[i])
		posters := make(map[int64]struct{})
		start, end := days[i].Date, days[i].Date+86400
		for _, msg := range s.messages[req.ChannelID] {
			if !msg.Deleted && msg.Action == nil && msg.Date >= start && msg.Date < end {
				posters[msg.SenderUserID] = struct{}{}
			}
		}
		days[i].Posters = len(posters)
		days[i].ViewSources = domain.BuildChannelStatsViewSources(viewSourcesByDay[i])
		sort.Slice(days[i].ByReaction, func(a, b int) bool {
			return days[i].ByReaction[a].Reaction.Key() < days[i].ByReaction[b].Reaction.Key()
		})
	}

	stats.Messages = domain.StatsValueAndPrev{Current: float64(currentMessages), Previous: float64(previousMessages)}
	stats.Viewers = domain.StatsValueAndPrev{Current: float64(len(currentViewerIDs)), Previous: float64(len(previousViewerIDs))}

	stats.Posters = domain.StatsValueAndPrev{Current: float64(len(currentPosters)), Previous: float64(len(previousPosters))}
	stats.ViewsPerPost = memoryStatsAverage(currentViews, currentMessages, previousViews, previousMessages)
	stats.SharesPerPost = memoryStatsAverage(currentShares, currentMessages, previousShares, previousMessages)
	stats.ReactionsPerPost = memoryStatsAverage(currentReactions, currentMessages, previousReactions, previousMessages)
	stats.Days = days
	if channel.Broadcast {
		stats.TopHours = viewHours
	} else {
		stats.TopHours = messageHours
	}
	stats.Weekdays = weekdays

	for userID, entry := range top {
		if userID == 0 || entry.messages == 0 {
			continue
		}
		stats.TopPosters = append(stats.TopPosters, domain.ChannelStatsTopPoster{
			UserID: userID, Messages: entry.messages, AvgChars: entry.chars / entry.messages,
		})
	}
	sort.Slice(stats.TopPosters, func(i, j int) bool {
		if stats.TopPosters[i].Messages != stats.TopPosters[j].Messages {
			return stats.TopPosters[i].Messages > stats.TopPosters[j].Messages
		}
		return stats.TopPosters[i].UserID < stats.TopPosters[j].UserID
	})
	if len(stats.TopPosters) > domain.MaxChannelStatsTopPosters {
		stats.TopPosters = stats.TopPosters[:domain.MaxChannelStatsTopPosters]
	}

	// Admin-log actions/top admins/top inviters over the same half-open period.
	adminEvents := append([]domain.ChannelAdminLogEvent(nil), s.adminLogs[req.ChannelID]...)
	admins := make(map[int64]*domain.ChannelStatsTopAdmin)
	inviters := make(map[int64]int)
	for _, event := range adminEvents {
		if event.Date < req.Period.MinDate || event.Date >= req.Period.MaxDate || event.UserID == 0 {
			continue
		}
		day, hasDay := dayIndex[memoryStatsDay(event.Date)]
		switch event.Type {
		case domain.ChannelAdminLogDeleteMessage:
			if hasDay {
				days[day].ActionsDeleted++
			}
			admin := ensureMemoryTopAdmin(admins, event.UserID)
			admin.Deleted++
		case domain.ChannelAdminLogEditMessage:
			if hasDay {
				days[day].ActionsEdited++
			}
		case domain.ChannelAdminLogParticipantBan:
			if hasDay {
				days[day].ActionsBlocked++
			}
			admin := ensureMemoryTopAdmin(admins, event.UserID)
			admin.Banned++
		case domain.ChannelAdminLogParticipantKick:
			if hasDay {
				days[day].ActionsBlocked++
			}
			admin := ensureMemoryTopAdmin(admins, event.UserID)
			admin.Kicked++
		case domain.ChannelAdminLogParticipantInvite:
			inviters[event.UserID]++
		case domain.ChannelAdminLogParticipantJoin:
			if event.Participant != nil && event.Participant.UserID != 0 && event.Participant.UserID != event.UserID {
				inviters[event.UserID]++
			}
		}
	}
	for _, admin := range admins {
		stats.TopAdmins = append(stats.TopAdmins, *admin)
	}
	sort.Slice(stats.TopAdmins, func(i, j int) bool {
		left := stats.TopAdmins[i].Deleted + stats.TopAdmins[i].Kicked + stats.TopAdmins[i].Banned
		right := stats.TopAdmins[j].Deleted + stats.TopAdmins[j].Kicked + stats.TopAdmins[j].Banned
		if left != right {
			return left > right
		}
		return stats.TopAdmins[i].UserID < stats.TopAdmins[j].UserID
	})
	if len(stats.TopAdmins) > domain.MaxChannelStatsTopAdmins {
		stats.TopAdmins = stats.TopAdmins[:domain.MaxChannelStatsTopAdmins]
	}
	for userID, count := range inviters {
		stats.TopInviters = append(stats.TopInviters, domain.ChannelStatsTopInviter{UserID: userID, Invitations: count})
	}
	sort.Slice(stats.TopInviters, func(i, j int) bool {
		if stats.TopInviters[i].Invitations != stats.TopInviters[j].Invitations {
			return stats.TopInviters[i].Invitations > stats.TopInviters[j].Invitations
		}
		return stats.TopInviters[i].UserID < stats.TopInviters[j].UserID
	})
	if len(stats.TopInviters) > domain.MaxChannelStatsTopInviters {
		stats.TopInviters = stats.TopInviters[:domain.MaxChannelStatsTopInviters]
	}

	messages := append([]domain.ChannelMessage(nil), s.messages[req.ChannelID]...)
	sort.Slice(messages, func(i, j int) bool {
		if messages[i].Date != messages[j].Date {
			return messages[i].Date > messages[j].Date
		}
		return messages[i].ID > messages[j].ID
	})
	for _, msg := range messages {
		if msg.Deleted || msg.Action != nil {
			continue
		}
		stats.RecentPosts = append(stats.RecentPosts, domain.ChannelStatsRecentPost{
			MessageID: msg.ID,
			Date:      msg.Date,
			Views:     msg.ViewsCount,
			Forwards:  forwardCounts[msg.ID],
			Reactions: memoryStatsReactionCount(s.reactions[req.ChannelID][msg.ID]),
		})
		if len(stats.RecentPosts) == domain.MaxChannelStatsRecentPosts {
			break
		}
	}
	s.mu.RUnlock()

	stats.Languages = memoryStatsLanguages(userStore, activeMemberIDs)
	if storyStore != nil {
		s.populateMemoryChannelStoryStats(storyStore, req, channelPeer, days, dayIndex, messageStoryShares, &stats)
		stats.StoryStatsResolved = true
	}
	category := domain.ChannelNotifyScopeKind(channel)
	stats.MuteHistoryComplete = true
	if notifyStore != nil {
		total := len(activeMemberIDs)
		enabled := memoryStatsEnabledNotifications(notifyStore, activeMemberIDs, channelPeer, category, req.Period.MaxDate)
		stats.EnabledNotifications = domain.StatsPercentValue{Part: float64(enabled), Total: float64(total)}
		events := notifyStore.notifySettingEventsForStats(membership.ActiveUserUnion(), req.Period.MaxDate)
		mutedByDay := domain.MutedMembersByDay(membership, days, req.Period, req.ChannelID, category, events)
		for i := range days {
			days[i].MutedMembers = mutedByDay[i]
		}
	} else {
		total := len(activeMemberIDs)
		stats.EnabledNotifications = domain.StatsPercentValue{Part: float64(total), Total: float64(total)}
	}
	if applyRollups {
		rollups, err := s.GetChannelStatsRollups(ctx, req.ChannelID, req.Period)
		if err != nil {
			return domain.ChannelStats{}, err
		}
		domain.ApplyChannelStatsRollups(&stats, rollups)
		previousPeriod := domain.StatsPeriod{MinDate: req.Period.PreviousMinDate(), MaxDate: req.Period.MinDate}
		if previousPeriod.Valid() {
			previousRollups, prevErr := s.GetChannelStatsRollups(ctx, req.ChannelID, previousPeriod)
			if prevErr != nil {
				return domain.ChannelStats{}, prevErr
			}
			if aggregate, ok := domain.AggregateChannelStatsRollupPeriod(req.Period, rollups, previousRollups); ok {
				domain.ApplyChannelStatsRollupPeriodAggregate(&stats, aggregate)
			}
		}
	}
	return stats, nil
}

type memoryStatsShareEvent struct {
	sourceID  int
	eventDate int
}

func (s *ChannelStore) populateMemoryChannelStoryStats(
	storyStore *StoryStore,
	req domain.ChannelStatsRequest,
	channelPeer domain.Peer,
	days []domain.ChannelStatsDay,
	dayIndex map[int]int,
	messageShares []memoryStatsShareEvent,
	stats *domain.ChannelStats,
) {
	prevMin := req.Period.PreviousMinDate()
	storyStore.mu.RLock()
	storiesByID := make(map[int]domain.Story)
	for key, story := range storyStore.stories {
		if key.peerType != domain.PeerTypeChannel || key.peerID != req.ChannelID ||
			story.Owner != channelPeer || story.Deleted {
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
	currentViewCounts := make(map[int]int)
	previousViewCounts := make(map[int]int)
	currentReactionCounts := make(map[int]int)
	previousReactionCounts := make(map[int]int)
	recentViews := make(map[int]int)
	recentReactions := make(map[int]int)
	seenViewStories := make(map[int]bool)
	for key, view := range storyStore.views {
		if key.peerType != domain.PeerTypeChannel || key.peerID != req.ChannelID {
			continue
		}
		story, exists := storiesByID[key.storyID]
		if !exists {
			continue
		}
		seenViewStories[key.storyID] = true
		recentViews[key.storyID]++
		if view.Reaction != nil {
			recentReactions[key.storyID]++
		}
		if _, ok := currentStoryIDs[key.storyID]; ok {
			currentViewCounts[key.storyID]++
			if view.Reaction != nil {
				currentReactionCounts[key.storyID]++
			}
		} else if _, ok := previousStoryIDs[key.storyID]; ok {
			previousViewCounts[key.storyID]++
			if view.Reaction != nil {
				previousReactionCounts[key.storyID]++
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
		_ = story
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
			currentViewCounts[id] += story.Views.ViewsCount
			currentReactionCounts[id] += reactionTotal
		} else if _, ok := previousStoryIDs[id]; ok {
			previousViewCounts[id] += story.Views.ViewsCount
			previousReactionCounts[id] += reactionTotal
		}
		if story.Date >= req.Period.MinDate && story.Date < req.Period.MaxDate {
			if i, ok := dayIndex[memoryStatsDay(story.Date)]; ok {
				days[i].StoryViews += story.Views.ViewsCount
				days[i].StoryReactions += reactionTotal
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
	for _, repost := range storyStore.stories {
		if repost.Deleted || !repost.Public || repost.Forward == nil {
			continue
		}
		sourcePeer := storyForwardSourcePeer(repost.Forward)
		if sourcePeer != channelPeer {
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
	for _, share := range messageShares {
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
	totalMap := func(m map[int]int) int {
		total := 0
		for _, value := range m {
			total += value
		}
		return total
	}
	currentStoryCount := len(currentStoryIDs)
	previousStoryCount := len(previousStoryIDs)
	stats.ViewsPerStory = memoryStatsAverage(totalMap(currentViewCounts), currentStoryCount, totalMap(previousViewCounts), previousStoryCount)
	stats.ReactionsPerStory = memoryStatsAverage(totalMap(currentReactionCounts), currentStoryCount, totalMap(previousReactionCounts), previousStoryCount)
	stats.SharesPerStory = memoryStatsAverage(currentShares, currentStoryCount, previousShares, previousStoryCount)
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
	for i, story := range recent {
		if i >= domain.MaxChannelStatsRecentPosts {
			break
		}
		stats.RecentStories = append(stats.RecentStories, domain.ChannelStatsRecentStory{
			StoryID:   story.ID,
			Date:      story.Date,
			Views:     recentViews[story.ID],
			Forwards:  recentForwards[story.ID],
			Reactions: recentReactions[story.ID],
		})
	}
	for i := range days {
		sort.Slice(days[i].StoryByReaction, func(a, b int) bool {
			return days[i].StoryByReaction[a].Reaction.Key() < days[i].StoryByReaction[b].Reaction.Key()
		})
	}
	storyStore.mu.RUnlock()
}

func (s *ChannelStore) GetChannelMessageStats(_ context.Context, req domain.ChannelMessageStatsRequest) (domain.ChannelMessageStats, error) {
	if req.ViewerUserID == 0 || req.ChannelID == 0 || req.MessageID <= 0 ||
		req.MessageID > domain.MaxMessageBoxID || !req.Period.Valid() {
		return domain.ChannelMessageStats{}, domain.ErrMessageIDInvalid
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	channel, _, err := s.statsAdminChannelLocked(req.ViewerUserID, req.ChannelID)
	if err != nil {
		return domain.ChannelMessageStats{}, err
	}
	message, ok := s.findMessageLocked(req.ChannelID, req.MessageID)
	if !ok || message.Deleted {
		return domain.ChannelMessageStats{}, domain.ErrMessageIDInvalid
	}
	days, dayIndex := newMemoryStatsDays(req.Period)
	for _, view := range s.msgViewers[req.ChannelID][req.MessageID] {
		viewedAt := view.Date
		if i, ok := dayIndex[memoryStatsDay(viewedAt)]; ok && viewedAt >= req.Period.MinDate && viewedAt < req.Period.MaxDate {
			days[i].Views++
		}
	}
	for _, rows := range s.reactions[req.ChannelID][req.MessageID] {
		for _, row := range rows {
			if i, ok := dayIndex[memoryStatsDay(row.Date)]; ok && row.Date >= req.Period.MinDate && row.Date < req.Period.MaxDate {
				days[i].Reactions++
				addMemoryStatsReaction(&days[i], row.Reaction)
			}
		}
	}
	for i := range days {
		sort.Slice(days[i].ByReaction, func(a, b int) bool {
			return days[i].ByReaction[a].Reaction.Key() < days[i].ByReaction[b].Reaction.Key()
		})
	}
	return domain.ChannelMessageStats{
		Channel: cloneChannel(channel), Message: cloneChannelMessage(message), Period: req.Period, Days: days,
	}, nil
}

func (s *ChannelStore) ListChannelMessagePublicForwards(_ context.Context, req domain.ChannelMessagePublicForwardListRequest) (domain.ChannelMessagePublicForwardList, error) {
	if req.ViewerUserID == 0 || req.ChannelID == 0 || req.MessageID <= 0 ||
		req.MessageID > domain.MaxMessageBoxID || req.Limit <= 0 || req.Limit > domain.MaxChannelMessagePublicForwards {
		return domain.ChannelMessagePublicForwardList{}, domain.ErrChannelInvalid
	}
	cursor, err := domain.ParseChannelMessagePublicForwardCursor(req.Offset)
	if err != nil {
		return domain.ChannelMessagePublicForwardList{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if _, _, err := s.statsAdminChannelLocked(req.ViewerUserID, req.ChannelID); err != nil {
		return domain.ChannelMessagePublicForwardList{}, err
	}
	source, ok := s.findMessageLocked(req.ChannelID, req.MessageID)
	if !ok || source.Deleted {
		return domain.ChannelMessagePublicForwardList{}, domain.ErrMessageIDInvalid
	}
	all := make([]domain.ChannelMessage, 0)
	for channelID, channel := range s.channels {
		if !memoryStatsPublicChannel(channel) {
			continue
		}
		for _, msg := range s.messages[channelID] {
			if memoryStatsForwardsPost(msg, req.ChannelID, req.MessageID) {
				all = append(all, cloneChannelMessage(msg))
			}
		}
	}
	sort.Slice(all, func(i, j int) bool { return memoryStatsForwardBefore(all[i], all[j]) })
	page := make([]domain.ChannelMessage, 0, req.Limit)
	for _, msg := range all {
		if cursor.Date != 0 && !memoryStatsForwardAfterCursor(msg, cursor) {
			continue
		}
		page = append(page, msg)
		if len(page) == req.Limit+1 {
			break
		}
	}
	next := ""
	if len(page) > req.Limit {
		page = page[:req.Limit]
		next = domain.FormatChannelMessagePublicForwardCursor(page[len(page)-1])
	}
	return domain.ChannelMessagePublicForwardList{Count: len(all), Messages: page, NextOffset: next}, nil
}

func (s *ChannelStore) statsAdminChannelLocked(userID, channelID int64) (domain.Channel, domain.ChannelMember, error) {
	channel, member, err := s.channelAndMemberLocked(userID, channelID)
	if err != nil {
		return domain.Channel{}, domain.ChannelMember{}, err
	}
	if member.Role != domain.ChannelRoleCreator && member.Role != domain.ChannelRoleAdmin {
		return domain.Channel{}, domain.ChannelMember{}, domain.ErrChannelAdminRequired
	}
	return channel, member, nil
}

func newMemoryStatsDays(period domain.StatsPeriod) ([]domain.ChannelStatsDay, map[int]int) {
	start := memoryStatsDay(period.MinDate)
	end := memoryStatsDay(period.MaxDate - 1)
	days := make([]domain.ChannelStatsDay, 0, (end-start)/86400+1)
	index := make(map[int]int)
	for date := start; date <= end; date += 86400 {
		index[date] = len(days)
		days = append(days, domain.ChannelStatsDay{Date: date})
	}
	return days, index
}

func memoryStatsDay(date int) int {
	if date <= 0 {
		return 0
	}
	return date - date%86400
}

func memoryStatsHour(date int) int {
	if date <= 0 {
		return 0
	}
	return (date % 86400) / 3600
}

func memoryStatsWeekday(date int) int {
	if date <= 0 {
		return 0
	}
	return (date/86400 + 4) % 7
}

func memoryStatsLanguages(users *UserStore, activeMemberIDs []int64) []domain.ChannelStatsLanguageCount {
	if len(activeMemberIDs) == 0 {
		return nil
	}
	counts := make(map[string]int, len(activeMemberIDs))
	if users == nil {
		counts[domain.UnknownStatsLanguage] = len(activeMemberIDs)
		return domain.BuildChannelStatsLanguages(counts)
	}
	users.mu.RLock()
	for _, userID := range activeMemberIDs {
		language := domain.UnknownStatsLanguage
		if user, ok := users.byID[userID]; ok && !user.Deleted {
			if normalized := domain.NormalizeUserLanguage(user.LanguageCode); normalized != "" {
				language = normalized
			}
		}
		counts[language]++
	}
	users.mu.RUnlock()
	return domain.BuildChannelStatsLanguages(counts)
}

func memoryStatsAverage(current, currentCount, previous, previousCount int) domain.StatsValueAndPrev {
	var out domain.StatsValueAndPrev
	if currentCount > 0 {
		out.Current = float64(current) / float64(currentCount)
	}
	if previousCount > 0 {
		out.Previous = float64(previous) / float64(previousCount)
	}
	return out
}

func ensureMemoryTopAdmin(admins map[int64]*domain.ChannelStatsTopAdmin, userID int64) *domain.ChannelStatsTopAdmin {
	admin, ok := admins[userID]
	if !ok {
		admin = &domain.ChannelStatsTopAdmin{UserID: userID}
		admins[userID] = admin
	}
	return admin
}

func addMemoryStatsReaction(day *domain.ChannelStatsDay, reaction domain.MessageReaction) {
	addMemoryStatsReactionList(&day.ByReaction, reaction)
}

func addMemoryStatsReactionList(list *[]domain.StatsReactionCount, reaction domain.MessageReaction) {
	key := reaction.Key()
	for i := range *list {
		if (*list)[i].Reaction.Key() == key {
			(*list)[i].Count++
			return
		}
	}
	*list = append(*list, domain.StatsReactionCount{Reaction: reaction, Count: 1})
}

func addMemoryStatsMessageKind(day *domain.ChannelStatsDay, kind string) {
	for i := range day.MessageKinds {
		if day.MessageKinds[i].Kind == kind {
			day.MessageKinds[i].Count++
			return
		}
	}
	day.MessageKinds = append(day.MessageKinds, domain.StatsMessageKindCount{Kind: kind, Count: 1})
}

func memoryStatsEnabledNotifications(notify *PasswordStore, userIDs []int64, peer domain.Peer, category domain.NotifyScopeKind, at int) int {
	if notify == nil || len(userIDs) == 0 {
		return len(userIDs)
	}
	notify.mu.RLock()
	defer notify.mu.RUnlock()
	enabled := 0
	for _, userID := range userIDs {
		var muteUntil *int
		if settings, ok := notify.notifySettings[notifySettingsKeyOf(userID, domain.NotifyScope{Kind: domain.NotifyScopePeer, Peer: peer})]; ok {
			muteUntil = settings.MuteUntil
		}
		if muteUntil == nil {
			if settings, ok := notify.notifySettings[notifySettingsKeyOf(userID, domain.NotifyScope{Kind: category})]; ok {
				muteUntil = settings.MuteUntil
			}
		}
		if muteUntil == nil || *muteUntil <= at {
			enabled++
		}
	}
	return enabled
}

func memoryStatsReactionCount(byUser map[int64][]domain.ChannelMessagePeerReaction) int {
	count := 0
	for _, rows := range byUser {
		count += len(rows)
	}
	return count
}

func (s *ChannelStore) publicForwardCountsLocked(sourceChannelID int64) map[int]int {
	counts := make(map[int]int)
	for channelID, channel := range s.channels {
		if !memoryStatsPublicChannel(channel) {
			continue
		}
		for _, msg := range s.messages[channelID] {
			if msg.Deleted || msg.Forward == nil || msg.Forward.From.Type != domain.PeerTypeChannel ||
				msg.Forward.From.ID != sourceChannelID || msg.Forward.ChannelPost <= 0 {
				continue
			}
			counts[msg.Forward.ChannelPost]++
		}
	}
	return counts
}

func memoryStatsPublicChannel(channel domain.Channel) bool {
	return !channel.Deleted && strings.TrimSpace(channel.Username) != "" && (channel.Broadcast || channel.Megagroup)
}

func memoryStatsForwardsPost(msg domain.ChannelMessage, channelID int64, messageID int) bool {
	return !msg.Deleted && msg.Forward != nil && msg.Forward.From.Type == domain.PeerTypeChannel &&
		msg.Forward.From.ID == channelID && msg.Forward.ChannelPost == messageID
}

func memoryStatsForwardBefore(a, b domain.ChannelMessage) bool {
	if a.Date != b.Date {
		return a.Date > b.Date
	}
	if a.ChannelID != b.ChannelID {
		return a.ChannelID < b.ChannelID
	}
	return a.ID > b.ID
}

func memoryStatsForwardAfterCursor(msg domain.ChannelMessage, cursor domain.ChannelMessagePublicForwardCursor) bool {
	return msg.Date < cursor.Date ||
		(msg.Date == cursor.Date && (msg.ChannelID > cursor.ChannelID ||
			(msg.ChannelID == cursor.ChannelID && msg.ID < cursor.MessageID)))
}
