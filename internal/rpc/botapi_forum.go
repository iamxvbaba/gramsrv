package rpc

import (
	"context"
	"errors"
	"time"

	"telesrv/internal/domain"
)

func (r *Router) BotAPICreateForumTopic(ctx context.Context, botID, chatID int64, name string, iconColor int, iconEmojiID int64) (domain.ChannelForumTopic, error) {
	if iconColor < 0 || iconColor > 0xFFFFFF {
		return domain.ChannelForumTopic{}, errors.New("VALUE_INVALID")
	}
	channelID, ok := botAPIRequireChannelPeer(chatID)
	if r == nil || r.deps.Channels == nil || botID == 0 || !ok {
		return domain.ChannelForumTopic{}, errors.New("CHAT_ID_INVALID")
	}
	res, err := r.deps.Channels.CreateForumTopic(ctx, botID, domain.CreateChannelForumTopicRequest{
		UserID: botID, ChannelID: channelID, Title: name,
		IconColor: iconColor, IconEmojiID: iconEmojiID,
		RandomID: randomNonZeroInt64(), Date: int(time.Now().Unix()),
	})
	if err != nil {
		return domain.ChannelForumTopic{}, botAPIChatError(err)
	}
	r.applyCreateForumTopicFanout(ctx, botID, res)
	return res.Topic, nil
}

func (r *Router) BotAPIEditForumTopic(ctx context.Context, botID, chatID int64, topicID int, title *string, iconEmojiID *int64) (domain.ChannelForumTopic, error) {
	channelID, ok := botAPIRequireChannelPeer(chatID)
	if r == nil || r.deps.Channels == nil || botID == 0 || !ok || topicID <= 0 {
		return domain.ChannelForumTopic{}, errors.New("CHAT_ID_INVALID")
	}
	res, err := r.deps.Channels.EditForumTopic(ctx, botID, domain.EditChannelForumTopicRequest{
		UserID: botID, ChannelID: channelID, TopicID: topicID,
		Title: title, IconEmojiID: iconEmojiID, Date: int(time.Now().Unix()),
	})
	if err != nil {
		return domain.ChannelForumTopic{}, botAPIChatError(err)
	}
	r.applyEditForumTopicFanout(ctx, botID, res)
	return res.Topic, nil
}

func (r *Router) BotAPISetForumTopicState(ctx context.Context, botID, chatID int64, topicID int, closed, hidden *bool) (domain.ChannelForumTopic, error) {
	channelID, ok := botAPIRequireChannelPeer(chatID)
	if r == nil || r.deps.Channels == nil || botID == 0 || !ok || topicID <= 0 {
		return domain.ChannelForumTopic{}, errors.New("CHAT_ID_INVALID")
	}
	res, err := r.deps.Channels.EditForumTopic(ctx, botID, domain.EditChannelForumTopicRequest{
		UserID: botID, ChannelID: channelID, TopicID: topicID,
		Closed: closed, Hidden: hidden, Date: int(time.Now().Unix()),
	})
	if err != nil {
		return domain.ChannelForumTopic{}, botAPIChatError(err)
	}
	r.applyEditForumTopicFanout(ctx, botID, res)
	return res.Topic, nil
}

func (r *Router) BotAPIDeleteForumTopic(ctx context.Context, botID, chatID int64, topicID int) error {
	channelID, ok := botAPIRequireChannelPeer(chatID)
	if r == nil || r.deps.Channels == nil || botID == 0 || !ok || topicID <= 0 {
		return errors.New("CHAT_ID_INVALID")
	}
	// DeleteForumTopicHistory removes at most one bounded page per call and
	// returns Offset=1 while messages remain; keep paging so the whole topic is
	// actually deleted and every page's delete event is fanned out.
	const maxPages = 1000
	for page := 0; page < maxPages; page++ {
		res, err := r.applyDeleteForumTopicHistory(ctx, botID, channelID, topicID)
		if err != nil {
			return botAPIChatError(err)
		}
		if res.Offset == 0 {
			return nil
		}
	}
	return nil
}
