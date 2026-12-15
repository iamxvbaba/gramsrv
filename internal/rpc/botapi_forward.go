package rpc

import (
	"context"
	"errors"
	"time"

	"telesrv/internal/domain"
)

// BotAPIForwardMessages forwards messageIDs from fromChatID into toChatID as the
// bot, preserving the original author header. It returns the newly created
// messages in request order.
func (r *Router) BotAPIForwardMessages(ctx context.Context, botID, toChatID, fromChatID int64, messageIDs []int, silent, protectContent bool, replyTo, topMsgID int) ([]domain.Message, error) {
	if r == nil || botID == 0 || len(messageIDs) == 0 || len(messageIDs) > domain.MaxForwardMessageIDs {
		return nil, errors.New("MESSAGE_ID_INVALID")
	}
	toPeer, ok := botAPIPeerFromChatID(toChatID)
	if !ok {
		return nil, errors.New("CHAT_ID_INVALID")
	}
	fromPeer, ok := botAPIPeerFromChatID(fromChatID)
	if !ok {
		return nil, errors.New("CHAT_ID_INVALID")
	}
	sources, err := r.forwardSources(ctx, botID, fromPeer, messageIDs)
	if err != nil {
		return nil, botAPIMessageError(err)
	}
	var reply *domain.MessageReply
	if replyTo > 0 {
		reply = &domain.MessageReply{Peer: toPeer, MessageID: replyTo}
	}
	if topMsgID > 0 && toPeer.Type == domain.PeerTypeChannel {
		var mergeErr error
		reply, mergeErr = mergeForwardTopMsgID(toPeer, reply, topMsgID, true)
		if mergeErr != nil {
			return nil, mergeErr
		}
	}
	date := int(time.Now().Unix())
	out := make([]domain.Message, 0, len(sources))
	for _, source := range sources {
		msg, err := r.botAPISendForwarded(ctx, botID, toPeer, source.body, source.entities, source.media, source.forward, nil, silent, protectContent, reply, date)
		if err != nil {
			return nil, err
		}
		out = append(out, msg)
	}
	return out, nil
}

// BotAPICopyMessages re-sends messageIDs from fromChatID into toChatID without
// the forward header. When hasCaption is set, each copied message's text is
// replaced by caption/entities (the Bot API copyMessage caption override).
func (r *Router) BotAPICopyMessages(ctx context.Context, botID, toChatID, fromChatID int64, messageIDs []int, caption string, hasCaption bool, entities []domain.MessageEntity, silent, protectContent bool, replyTo int, topMsgID int, markup *domain.MessageReplyMarkup) ([]domain.Message, error) {
	if r == nil || botID == 0 || len(messageIDs) == 0 || len(messageIDs) > domain.MaxForwardMessageIDs {
		return nil, errors.New("MESSAGE_ID_INVALID")
	}
	toPeer, ok := botAPIPeerFromChatID(toChatID)
	if !ok {
		return nil, errors.New("CHAT_ID_INVALID")
	}
	fromPeer, ok := botAPIPeerFromChatID(fromChatID)
	if !ok {
		return nil, errors.New("CHAT_ID_INVALID")
	}
	if err := domain.ValidateReplyMarkup(markup); err != nil {
		return nil, replyMarkupErr(err)
	}
	if markup != nil {
		if err := r.validateReplyMarkupForPeer(ctx, botID, toPeer, markup); err != nil {
			return nil, err
		}
	}
	sources, err := r.forwardSources(ctx, botID, fromPeer, messageIDs)
	if err != nil {
		return nil, botAPIMessageError(err)
	}
	var reply *domain.MessageReply
	if replyTo > 0 {
		reply = &domain.MessageReply{Peer: toPeer, MessageID: replyTo}
	}
	if topMsgID > 0 && toPeer.Type == domain.PeerTypeChannel {
		var mergeErr error
		reply, mergeErr = mergeForwardTopMsgID(toPeer, reply, topMsgID, true)
		if mergeErr != nil {
			return nil, mergeErr
		}
	}
	date := int(time.Now().Unix())
	// A reply_markup only makes sense on a single copied message; the batch
	// methods do not document one.
	var singleMarkup *domain.MessageReplyMarkup
	if len(sources) == 1 {
		singleMarkup = markup
	}
	out := make([]domain.Message, 0, len(sources))
	for _, source := range sources {
		body, msgEntities := source.body, source.entities
		if hasCaption {
			body, msgEntities = caption, entities
		}
		msg, err := r.botAPISendForwarded(ctx, botID, toPeer, body, msgEntities, source.media, nil, singleMarkup, silent, protectContent, reply, date)
		if err != nil {
			return nil, err
		}
		out = append(out, msg)
	}
	return out, nil
}

func (r *Router) botAPISendForwarded(ctx context.Context, botID int64, toPeer domain.Peer, body string, entities []domain.MessageEntity, media *domain.MessageMedia, forward *domain.MessageForward, markup *domain.MessageReplyMarkup, silent, protectContent bool, reply *domain.MessageReply, date int) (domain.Message, error) {
	if err := r.rejectBotAPIText(ctx, botID, body); err != nil {
		return domain.Message{}, err
	}
	if toPeer.Type == domain.PeerTypeChannel {
		if r.deps.Channels == nil {
			return domain.Message{}, errors.New("CHAT_ID_INVALID")
		}
		mentionUserIDs := r.mentionUserIDsFromDomain(ctx, botID, body, entities)
		res, err := r.deps.Channels.SendMessage(ctx, botID, domain.SendChannelMessageRequest{
			UserID: botID, ChannelID: toPeer.ID, RandomID: randomNonZeroInt64(),
			Message: body, Entities: append([]domain.MessageEntity(nil), entities...), Media: media,
			MentionUserIDs: mentionUserIDs, SkipRecipientLookup: true,
			PostAuthor: r.channelPostAuthorName(ctx, botID),
			Silent:     silent, NoForwards: protectContent, ReplyTo: reply, Forward: forward, ReplyMarkup: markup, Date: date,
		})
		if err != nil {
			return domain.Message{}, botAPIChannelSendErr(err)
		}
		if !res.Duplicate {
			r.enqueueChannelMessageFanout(ctx, botID, res, nil)
			r.pushChannelDiscussionUpdate(ctx, botID, res.Discussion)
			r.maybeEnqueueWebPageResolve(botID, domain.Peer{Type: domain.PeerTypeChannel, ID: toPeer.ID}, res.Message.ID, res.Message.Media)
		}
		return botAPIMessageFromChannel(botID, res.Message), nil
	}
	if r.deps.Messages == nil {
		return domain.Message{}, errors.New("CHAT_ID_INVALID")
	}
	if r.deps.Users != nil && toPeer.ID != botID {
		if _, found, err := r.deps.Users.ByID(ctx, botID, toPeer.ID); err != nil {
			return domain.Message{}, err
		} else if !found {
			return domain.Message{}, errors.New("CHAT_ID_INVALID")
		}
	}
	sent, err := r.deps.Messages.SendPrivateText(ctx, botID, domain.SendPrivateTextRequest{
		SenderUserID: botID, RecipientUserID: toPeer.ID, RandomID: randomNonZeroInt64(),
		Message: body, Entities: append([]domain.MessageEntity(nil), entities...), Media: media,
		Silent: silent, NoForwards: protectContent, ReplyTo: reply, Forward: forward, ReplyMarkup: markup, Date: date,
	})
	if err != nil {
		return domain.Message{}, botAPIMessageError(err)
	}
	return sent.SenderMessage, nil
}

// botAPIMessageError maps message business errors onto Bot API markers.
func botAPIMessageError(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, domain.ErrMessageIDInvalid):
		return errors.New("MESSAGE_ID_INVALID")
	case errors.Is(err, domain.ErrMessageAuthorRequired):
		return errors.New("MESSAGE_AUTHOR_REQUIRED")
	case errors.Is(err, domain.ErrMessageNotModified):
		return errors.New("MESSAGE_NOT_MODIFIED")
	case errors.Is(err, domain.ErrMessageEmpty):
		return errors.New("MESSAGE_EMPTY")
	case errors.Is(err, domain.ErrChatForwardsRestricted):
		return errors.New("CHAT_FORWARDS_RESTRICTED")
	case errors.Is(err, domain.ErrMessageRandomIDDuplicate):
		return errors.New("MESSAGE_ID_INVALID")
	case errors.Is(err, domain.ErrStarsInsufficient):
		return errors.New("BALANCE_TOO_LOW")
	}
	// Fall back to the channel mapping before returning the raw error.
	if mapped := botAPIChatError(err); mapped != err {
		return mapped
	}
	return err
}
