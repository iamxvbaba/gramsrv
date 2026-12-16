package memory

import (
	"context"
	"sort"

	"telesrv/internal/domain"
)

func (s *ChannelStore) pollHasUnreadVotesLocked(ctx context.Context, pollID, creatorUserID int64, readDate int) bool {
	if s.polls == nil || pollID == 0 {
		return false
	}
	def, found, err := s.polls.GetPollDefinition(ctx, pollID)
	if err != nil || !found || def.CreatorUserID != creatorUserID {
		return false
	}
	counts, err := s.polls.PollVoteCountAfter(ctx, []int64{pollID}, readDate)
	if err != nil {
		return false
	}
	return counts[pollID] > 0
}

// UnreadPollVotesReady implements store.UnreadPollVotesReadiness.
func (s *ChannelStore) UnreadPollVotesReady() bool {
	return s != nil && s.polls != nil
}

// ListChannelUnreadPollVoteMessages implements store.ChannelUnreadPollVoteStore.
func (s *ChannelStore) ListChannelUnreadPollVoteMessages(ctx context.Context, viewerUserID int64, filter domain.UnreadPollVotesFilter) (domain.ChannelHistory, error) {
	if viewerUserID == 0 || filter.Peer.Type != domain.PeerTypeChannel || filter.Peer.ID == 0 {
		return domain.ChannelHistory{}, domain.ErrChannelInvalid
	}
	channelID := filter.Peer.ID
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > domain.MaxGetMessageIDs {
		limit = domain.MaxGetMessageIDs
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	channel, member, _, err := s.channelForViewerLocked(viewerUserID, channelID)
	if err != nil {
		return domain.ChannelHistory{}, err
	}
	monoforumUserView := channel.Monoforum && !member.CanManageDirectMessages()
	matched := make([]domain.ChannelMessage, 0)
	for _, msg := range s.messages[channelID] {
		if msg.Deleted || msg.ID <= member.AvailableMinID {
			continue
		}
		if channel.Monoforum {
			if monoforumUserView && msg.SavedPeer != (domain.Peer{Type: domain.PeerTypeUser, ID: viewerUserID}) {
				continue
			}
			if !monoforumUserView && msg.SavedPeer.ID != 0 {
				continue
			}
		}
		if filter.TopMsgID > 0 && !channelMessageMatchesTopic(msg, filter.TopMsgID) {
			continue
		}
		if filter.MaxID > 0 && msg.ID > filter.MaxID {
			continue
		}
		if filter.MinID > 0 && msg.ID <= filter.MinID {
			continue
		}
		if msg.Media == nil || msg.Media.Kind != domain.MessageMediaKindPoll || msg.Media.Poll == nil || msg.Media.Poll.ID == 0 {
			continue
		}
		if !s.pollHasUnreadVotesLocked(ctx, msg.Media.Poll.ID, viewerUserID, filter.ReadDate) {
			continue
		}
		matched = append(matched, cloneChannelMessage(msg))
	}
	sort.SliceStable(matched, func(i, j int) bool { return matched[i].ID > matched[j].ID })
	total := len(matched)
	out := domain.ChannelHistory{Channel: channel, Self: member, Count: total}
	if channel.Monoforum && channel.LinkedMonoforumID != 0 {
		if parent, ok := s.channels[channel.LinkedMonoforumID]; ok && !parent.Deleted {
			out.Channels = append(out.Channels, cloneChannel(parent))
		}
	}
	if total == 0 {
		return out, nil
	}
	addOffset := domain.ClampMessageHistoryAddOffset(filter.AddOffset)
	var page []domain.ChannelMessage
	switch {
	case addOffset < 0 && addOffset+limit > 0:
		fwdLimit := min(-addOffset, limit)
		bwdLimit := limit + addOffset
		newer := make([]domain.ChannelMessage, 0, fwdLimit)
		for i := len(matched) - 1; i >= 0 && len(newer) < fwdLimit; i-- {
			if filter.OffsetID > 0 && matched[i].ID > filter.OffsetID {
				newer = append(newer, matched[i])
			}
		}
		older := make([]domain.ChannelMessage, 0, bwdLimit)
		for _, msg := range matched {
			if filter.OffsetID > 0 && msg.ID > filter.OffsetID {
				continue
			}
			older = append(older, msg)
			if len(older) == bwdLimit {
				break
			}
		}
		page = append(newer, older...)
		sort.SliceStable(page, func(i, j int) bool { return page[i].ID > page[j].ID })
	case addOffset < 0:
		newer := make([]domain.ChannelMessage, 0, limit)
		for i := len(matched) - 1; i >= 0 && len(newer) < limit; i-- {
			if filter.OffsetID > 0 && matched[i].ID > filter.OffsetID {
				newer = append(newer, matched[i])
			}
		}
		sort.SliceStable(newer, func(i, j int) bool { return newer[i].ID > newer[j].ID })
		page = newer
	default:
		skipped := 0
		for _, msg := range matched {
			if filter.OffsetID > 0 && msg.ID >= filter.OffsetID {
				continue
			}
			if skipped < addOffset {
				skipped++
				continue
			}
			page = append(page, msg)
			if len(page) == limit {
				break
			}
		}
	}
	out.Messages = make([]domain.ChannelMessage, 0, len(page))
	for _, msg := range page {
		out.Messages = append(out.Messages, cloneChannelMessage(msg))
	}
	s.populateChannelMessageRepliesLocked(viewerUserID, channelID, out.Messages)
	s.populateChannelMessageReactionsLocked(viewerUserID, channel, out.Messages)
	return out, nil
}

// UnreadPollVotesReady implements store.UnreadPollVotesReadiness.
func (s *MessageStore) UnreadPollVotesReady() bool {
	return s != nil && s.polls != nil
}

// ListUnreadPollVoteMessages implements store.MessageUnreadPollVoteStore.
func (s *MessageStore) ListUnreadPollVoteMessages(ctx context.Context, userID int64, filter domain.UnreadPollVotesFilter) (domain.MessageList, error) {
	if userID == 0 || filter.Peer.Type != domain.PeerTypeUser || filter.Peer.ID == 0 {
		return domain.MessageList{}, domain.ErrMessageIDInvalid
	}
	if s.polls == nil {
		return domain.MessageList{}, nil
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > domain.MaxGetMessageIDs {
		limit = domain.MaxGetMessageIDs
	}
	s.mu.RLock()
	candidates := make([]domain.Message, 0)
	for _, msg := range s.m[userID] {
		if msg.Deleted || msg.Peer != filter.Peer {
			continue
		}
		if filter.MaxID > 0 && msg.ID >= filter.MaxID {
			continue
		}
		if filter.MinID > 0 && msg.ID <= filter.MinID {
			continue
		}
		if msg.Media == nil || msg.Media.Kind != domain.MessageMediaKindPoll || msg.Media.Poll == nil || msg.Media.Poll.ID == 0 {
			continue
		}
		candidates = append(candidates, cloneMessage(msg))
	}
	s.mu.RUnlock()
	matched := make([]domain.Message, 0, len(candidates))
	for _, msg := range candidates {
		pollID := msg.Media.Poll.ID
		def, found, err := s.polls.GetPollDefinition(ctx, pollID)
		if err != nil || !found || def.CreatorUserID != userID {
			continue
		}
		counts, err := s.polls.PollVoteCountAfter(ctx, []int64{pollID}, filter.ReadDate)
		if err != nil || counts[pollID] <= 0 {
			continue
		}
		matched = append(matched, msg)
	}
	sort.SliceStable(matched, func(i, j int) bool { return matched[i].ID > matched[j].ID })
	total := len(matched)
	if total == 0 {
		return domain.MessageList{Count: 0}, nil
	}
	pageFilter := domain.MessageFilter{
		HasPeer:   true,
		Peer:      filter.Peer,
		OffsetID:  filter.OffsetID,
		AddOffset: domain.ClampMessageHistoryAddOffset(filter.AddOffset),
		Limit:     limit,
	}
	page := pageMessageHistory(matched, pageFilter, limit)
	if len(page) == 0 {
		return domain.MessageList{Count: total}, nil
	}
	ids := make([]int, 0, len(page))
	for _, msg := range page {
		ids = append(ids, msg.ID)
	}
	list, err := s.GetByIDs(ctx, userID, ids)
	if err != nil {
		return domain.MessageList{}, err
	}
	list.Count = total
	return list, nil
}
