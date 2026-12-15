package rpc

import (
	"context"
	"errors"

	"github.com/iamxvbaba/td/tg"
	"go.uber.org/zap"

	"telesrv/internal/domain"
)

// Shared channel mutation helpers. Each one performs the app-service mutation
// and every RPC-side side effect (cache invalidation, online membership index,
// feed cleanup, durable channel state, update fan-out) exactly once, so both the
// MTProto handlers and the HTTP Bot API gateway keep clients and indexes in sync.

func (r *Router) applyChannelLeave(ctx context.Context, userID, channelID int64) (domain.CreateChannelResult, *tg.Updates, error) {
	res, err := r.deps.Channels.LeaveChannel(ctx, userID, channelID, int(r.clock.Now().Unix()))
	if err != nil {
		return domain.CreateChannelResult{}, nil, err
	}
	if r.deps.Feed != nil {
		if err := r.deps.Feed.RemoveFeedNewsChannel(ctx, userID, res.Channel.ID); err != nil {
			r.log.Warn("remove news channel after leave failed",
				zap.Int64("user_id", userID), zap.Int64("channel_id", res.Channel.ID), zap.Error(err))
		}
	}
	r.invalidateChannelFullBotInfoCacheForChannel(res.Channel.ID)
	r.removeOnlineChannelMemberships(res.Channel.ID, userID)
	r.recordChannelStateForUser(ctx, userID, res.Channel.ID, true)
	updates := r.channelOperationUpdates(ctx, userID, res)
	r.pushChannelUpdates(ctx, userID, res.Channel.ID, res.Recipients, func(viewerUserID int64) *tg.Updates {
		return r.channelOperationUpdates(ctx, viewerUserID, res)
	})
	return res, updates, nil
}

func (r *Router) applyChannelEditTitle(ctx context.Context, userID, channelID int64, title string) (domain.EditChannelTitleResult, *tg.Updates, error) {
	res, err := r.deps.Channels.EditTitle(ctx, userID, domain.EditChannelTitleRequest{
		UserID:    userID,
		ChannelID: channelID,
		Title:     title,
		Date:      int(r.clock.Now().Unix()),
	})
	if err != nil {
		return domain.EditChannelTitleResult{}, nil, err
	}
	r.invalidateRPCProjectionForChannel(res.Channel.ID)
	updates := r.channelTitleUpdates(ctx, userID, res)
	r.pushChannelUpdates(ctx, userID, res.Channel.ID, res.Recipients, func(viewerUserID int64) *tg.Updates {
		return r.channelStateUpdates(viewerUserID, res.Channel)
	})
	if res.Event.Pts != 0 {
		r.enqueueChannelMessageFanout(ctx, userID, domain.SendChannelMessageResult{
			Channel:    res.Channel,
			Message:    res.Message,
			Event:      res.Event,
			Recipients: res.Recipients,
		}, nil)
	}
	return res, updates, nil
}

func (r *Router) applyChannelEditPhoto(ctx context.Context, userID, channelID int64, photo *domain.Photo) (domain.SetChannelPhotoResult, *tg.Updates, error) {
	res, err := r.deps.Channels.SetPhoto(ctx, userID, channelID, photo, int(r.clock.Now().Unix()))
	if err != nil {
		return domain.SetChannelPhotoResult{}, nil, err
	}
	r.invalidateRPCProjectionForChannel(res.Channel.ID)
	updates := r.channelPhotoUpdates(ctx, userID, res)
	r.pushChannelUpdates(ctx, userID, res.Channel.ID, res.Recipients, func(viewerUserID int64) *tg.Updates {
		return r.channelStateUpdates(viewerUserID, res.Channel)
	})
	if res.Event.Pts != 0 {
		r.enqueueChannelMessageFanout(ctx, userID, domain.SendChannelMessageResult{
			Channel:    res.Channel,
			Message:    res.Message,
			Event:      res.Event,
			Recipients: res.Recipients,
		}, nil)
	}
	return res, updates, nil
}

func (r *Router) applyChannelDeletePhoto(ctx context.Context, userID, channelID int64) (domain.SetChannelPhotoResult, error) {
	res, err := r.deps.Channels.SetPhoto(ctx, userID, channelID, nil, int(r.clock.Now().Unix()))
	if err != nil {
		return domain.SetChannelPhotoResult{}, err
	}
	r.invalidateRPCProjectionForChannel(res.Channel.ID)
	r.pushChannelUpdates(ctx, userID, res.Channel.ID, res.Recipients, func(viewerUserID int64) *tg.Updates {
		return r.channelStateUpdates(viewerUserID, res.Channel)
	})
	if res.Event.Pts != 0 {
		r.enqueueChannelMessageFanout(ctx, userID, domain.SendChannelMessageResult{
			Channel:    res.Channel,
			Message:    res.Message,
			Event:      res.Event,
			Recipients: res.Recipients,
		}, nil)
	}
	return res, nil
}

func (r *Router) applyChannelEditAbout(ctx context.Context, userID, channelID int64, about string) (domain.Channel, error) {
	channel, err := r.deps.Channels.EditAbout(ctx, userID, domain.EditChannelAboutRequest{
		UserID:    userID,
		ChannelID: channelID,
		About:     about,
		Date:      int(r.clock.Now().Unix()),
	})
	if err != nil {
		return domain.Channel{}, err
	}
	r.pushChannelStateToMembers(ctx, userID, channel)
	return channel, nil
}

func (r *Router) applyChannelSetPinned(ctx context.Context, userID, channelID int64, messageID int, pinned, silent bool) (domain.UpdateChannelPinnedMessageResult, *tg.Updates, error) {
	res, err := r.deps.Channels.UpdatePinnedMessage(ctx, userID, domain.UpdateChannelPinnedMessageRequest{
		UserID:    userID,
		ChannelID: channelID,
		MessageID: messageID,
		Pinned:    pinned,
		Silent:    silent,
		Date:      int(r.clock.Now().Unix()),
	})
	if err != nil {
		return domain.UpdateChannelPinnedMessageResult{}, nil, err
	}
	r.invalidateRPCProjectionForChannel(res.Channel.ID)
	updates := r.channelPinnedUpdates(userID, res)
	r.enqueueChannelFanout(ctx, channelFanoutMessageBox, userID, res.Channel.ID, res.Event.Pts, res.Recipients, func(_ context.Context, viewerUserID int64) *tg.Updates {
		return r.channelPinnedUpdates(viewerUserID, res)
	})
	return res, updates, nil
}

// applyChannelUnpinAll performs unpinAll and its fan-out. ErrChannelNotModified
// is returned unchanged so callers can keep their existing no-op semantics.
func (r *Router) applyChannelUnpinAll(ctx context.Context, userID, channelID int64) (domain.UpdateChannelPinnedMessageResult, error) {
	res, err := r.deps.Channels.UnpinAllMessages(ctx, userID, domain.UnpinAllChannelMessagesRequest{
		UserID:    userID,
		ChannelID: channelID,
		Date:      int(r.clock.Now().Unix()),
	})
	if err != nil {
		return domain.UpdateChannelPinnedMessageResult{}, err
	}
	r.invalidateRPCProjectionForChannel(res.Channel.ID)
	r.enqueueChannelFanout(ctx, channelFanoutMessageBox, userID, res.Channel.ID, res.Event.Pts, res.Recipients, func(_ context.Context, viewerUserID int64) *tg.Updates {
		return r.channelPinnedUpdates(viewerUserID, res)
	})
	return res, nil
}

func (r *Router) applyChannelEditAdmin(ctx context.Context, userID, channelID, memberID int64, rights domain.ChannelAdminRights, rankSet bool, rank string) (domain.EditChannelAdminResult, *tg.Updates, error) {
	res, err := r.deps.Channels.EditAdmin(ctx, userID, domain.EditChannelAdminRequest{
		UserID:      userID,
		ChannelID:   channelID,
		MemberID:    memberID,
		AdminRights: rights,
		RankSet:     rankSet,
		Rank:        rank,
		Date:        int(r.clock.Now().Unix()),
	})
	if err != nil {
		return domain.EditChannelAdminResult{}, nil, err
	}
	r.invalidateChannelFullBotInfoCacheForChannel(res.Channel.ID)
	if res.Participant.Status == domain.ChannelMemberActive {
		r.addOnlineChannelMemberships(res.Channel.ID, res.Participant.UserID)
	} else {
		r.removeOnlineChannelMemberships(res.Channel.ID, res.Participant.UserID)
	}
	cache := newViewerPeerCache(r)
	updates := r.channelParticipantUpdatesWithPeerCache(ctx, userID, userID, res.Channel, res.Previous, res.Participant, res.Date, cache)
	r.pushChannelUpdates(ctx, userID, res.Channel.ID, res.Recipients, func(viewerUserID int64) *tg.Updates {
		return r.channelParticipantUpdatesWithPeerCache(ctx, viewerUserID, userID, res.Channel, res.Previous, res.Participant, res.Date, cache)
	})
	return res, updates, nil
}

func (r *Router) applyChannelEditBanned(ctx context.Context, userID, channelID int64, participant domain.Peer, rights domain.ChannelBannedRights) (domain.EditChannelBannedResult, *tg.Updates, error) {
	res, err := r.deps.Channels.EditBanned(ctx, userID, domain.EditChannelBannedRequest{
		UserID:       userID,
		ChannelID:    channelID,
		Participant:  participant,
		BannedRights: rights,
		Date:         int(r.clock.Now().Unix()),
	})
	if err != nil {
		return domain.EditChannelBannedResult{}, nil, err
	}
	r.invalidateChannelFullBotInfoCacheForChannel(res.Channel.ID)
	if res.Participant.Status == domain.ChannelMemberActive {
		r.addOnlineChannelMemberships(res.Channel.ID, res.Participant.UserID)
	} else {
		r.removeOnlineChannelMemberships(res.Channel.ID, res.Participant.UserID)
		if r.deps.Feed != nil {
			if err := r.deps.Feed.RemoveFeedNewsChannel(ctx, res.Participant.UserID, res.Channel.ID); err != nil {
				r.log.Warn("remove news channel after kick/ban failed",
					zap.Int64("user_id", res.Participant.UserID), zap.Int64("channel_id", res.Channel.ID), zap.Error(err))
			}
		}
	}
	if res.Participant.Status == domain.ChannelMemberKicked && res.Previous.Status == domain.ChannelMemberActive {
		r.recordChannelStateForUser(ctx, res.Participant.UserID, res.Channel.ID, false)
	}
	cache := newViewerPeerCache(r)
	build := func(viewerUserID int64) *tg.Updates {
		updates := r.channelParticipantUpdatesWithPeerCache(ctx, viewerUserID, userID, res.Channel, res.Previous, res.Participant, res.Date, cache)
		if updates != nil && res.ServiceEvent.Pts != 0 {
			if update := tgChannelUpdate(viewerUserID, res.ServiceEvent); update != nil {
				updates.Updates = append([]tg.UpdateClass{update}, updates.Updates...)
			}
		}
		return updates
	}
	updates := build(userID)
	r.pushChannelUpdates(ctx, userID, res.Channel.ID, res.Recipients, build)
	return res, updates, nil
}

func (r *Router) applyChannelDefaultBannedRights(ctx context.Context, userID, channelID int64, rights domain.ChannelBannedRights) (domain.Channel, tg.UpdatesClass, error) {
	channel, err := r.deps.Channels.EditDefaultBannedRights(ctx, userID, domain.EditChannelDefaultBannedRightsRequest{
		UserID:       userID,
		ChannelID:    channelID,
		BannedRights: rights,
		Date:         int(r.clock.Now().Unix()),
	})
	if err != nil {
		return domain.Channel{}, nil, err
	}
	return channel, r.channelStateMutationUpdates(ctx, userID, channel), nil
}

// applyDeleteChannelParticipantHistoryPage deletes one bounded participant
// history page and enqueues its delete fan-out, mirroring the MTProto handler.
func (r *Router) applyDeleteChannelParticipantHistoryPage(ctx context.Context, userID, channelID, participantUserID int64) (domain.DeleteChannelHistoryResult, error) {
	res, err := r.deps.Channels.DeleteParticipantHistory(ctx, userID, domain.DeleteChannelParticipantHistoryRequest{
		UserID:            userID,
		ChannelID:         channelID,
		ParticipantUserID: participantUserID,
		Date:              int(r.clock.Now().Unix()),
	})
	if err != nil {
		return domain.DeleteChannelHistoryResult{}, err
	}
	if res.Event.Pts != 0 {
		r.enqueueChannelFanout(ctx, channelFanoutMembers, userID, res.Channel.ID, res.Event.Pts, res.Recipients, func(_ context.Context, viewerUserID int64) *tg.Updates {
			return r.channelDeleteMessagesUpdates(viewerUserID, res.Channel, res.Event)
		})
	}
	return res, nil
}

// applyDeleteForumTopicHistory deletes one bounded forum-topic history page and
// enqueues its channel delete fan-out.
func (r *Router) applyDeleteForumTopicHistory(ctx context.Context, userID, channelID int64, topicID int) (domain.DeleteChannelHistoryResult, error) {
	res, err := r.deps.Channels.DeleteForumTopicHistory(ctx, userID, domain.DeleteChannelForumTopicHistoryRequest{
		UserID:    userID,
		ChannelID: channelID,
		TopicID:   topicID,
		Date:      int(r.clock.Now().Unix()),
	})
	if err != nil {
		return domain.DeleteChannelHistoryResult{}, err
	}
	if res.Event.Pts != 0 {
		r.enqueueChannelFanout(ctx, channelFanoutMessageBox, userID, res.Channel.ID, res.Event.Pts, res.Recipients, func(_ context.Context, viewerUserID int64) *tg.Updates {
			return &tg.Updates{
				Updates: []tg.UpdateClass{tgChannelUpdate(viewerUserID, res.Event)},
				Chats:   []tg.ChatClass{tgChannelChatMin(viewerUserID, res.Channel)},
				Date:    res.Event.Date,
				Seq:     0,
			}
		})
	}
	return res, nil
}

func (r *Router) applyCreateForumTopicFanout(ctx context.Context, userID int64, res domain.CreateChannelForumTopicResult) {
	if res.Duplicate {
		return
	}
	r.enqueueChannelMessageFanout(ctx, userID, domain.SendChannelMessageResult{
		Channel:    res.Channel,
		Message:    res.Message,
		Event:      res.Event,
		Recipients: res.Recipients,
		Duplicate:  res.Duplicate,
	}, nil)
}

func (r *Router) applyEditForumTopicFanout(ctx context.Context, userID int64, res domain.EditChannelForumTopicResult) {
	r.enqueueChannelMessageFanout(ctx, userID, domain.SendChannelMessageResult{
		Channel:    res.Channel,
		Message:    res.Message,
		Event:      res.Event,
		Recipients: res.Recipients,
	}, nil)
}

// botAPIPollError maps poll mutation errors onto Bot API markers.
func botAPIPollError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, domain.ErrPollNotCreator):
		return errors.New("MESSAGE_AUTHOR_REQUIRED")
	case errors.Is(err, domain.ErrPollNotFound), errors.Is(err, domain.ErrPollInvalid), errors.Is(err, domain.ErrMessageIDInvalid):
		return errors.New("MESSAGE_ID_INVALID")
	case errors.Is(err, domain.ErrPollClosed):
		return errors.New("POLL_CLOSED")
	case errors.Is(err, domain.ErrPollOptionInvalid):
		return errors.New("OPTION_INVALID")
	case errors.Is(err, domain.ErrPollRevoteNotAllowed):
		return errors.New("REVOTE_NOT_ALLOWED")
	case errors.Is(err, domain.ErrPollNotPublic):
		return errors.New("POLL_NOT_PUBLIC")
	default:
		return botAPIChatError(err)
	}
}
