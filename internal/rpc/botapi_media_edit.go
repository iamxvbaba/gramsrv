package rpc

import (
	"context"
	"errors"
	"math"
	"time"
	"unicode/utf8"

	"github.com/iamxvbaba/td/tg"

	"telesrv/internal/domain"
)

// BotAPIEditMessageMedia replaces the media of a message the bot sent.
func (r *Router) BotAPIEditMessageMedia(ctx context.Context, botID, chatID int64, messageID int, kind string, file domain.BotAPIFileInput, caption string, entities []domain.MessageEntity, setReplyMarkup bool, markup *domain.MessageReplyMarkup) (domain.Message, error) {
	if r == nil || r.deps.Files == nil || botID == 0 {
		return domain.Message{}, errors.New("BOT_INVALID")
	}
	peer, ok := botAPIPeerFromChatID(chatID)
	if !ok {
		return domain.Message{}, errors.New("CHAT_ID_INVALID")
	}
	if messageID <= 0 || messageID > domain.MaxMessageBoxID {
		return domain.Message{}, errors.New("MESSAGE_ID_INVALID")
	}
	if utf8.RuneCountInString(caption) > domain.MaxEphemeralCaptionLength {
		return domain.Message{}, errors.New("MESSAGE_TOO_LONG")
	}
	// Validate target/markup/content policy before resolving or fetching media.
	stored, err := r.botAPISentMessage(ctx, botID, peer, messageID)
	if err != nil {
		return domain.Message{}, botAPIMessageError(err)
	}
	if !stored.out {
		return domain.Message{}, errors.New("MESSAGE_AUTHOR_REQUIRED")
	}
	if err := r.rejectBotAPIText(ctx, botID, caption); err != nil {
		return domain.Message{}, err
	}
	if setReplyMarkup {
		if err := domain.ValidateReplyMarkup(markup); err != nil {
			return domain.Message{}, replyMarkupErr(err)
		}
		if err := r.validateReplyMarkupForPeer(ctx, botID, peer, markup); err != nil {
			return domain.Message{}, err
		}
	}
	media, err := r.botAPIFileMedia(ctx, botID, kind, file)
	if err != nil {
		return domain.Message{}, err
	}
	return r.botAPIEditMessageWithMedia(ctx, botID, chatID, messageID, media, caption, entities, setReplyMarkup, markup)
}

// BotAPIEditMessageLiveLocation updates the coordinates of a live-location
// message the bot sent, keeping its share window and heading unless overridden.
func (r *Router) BotAPIEditMessageLiveLocation(ctx context.Context, botID, chatID int64, messageID int, lat, long, horizontalAccuracy float64, heading, proximityRadius int, setReplyMarkup bool, markup *domain.MessageReplyMarkup) (domain.Message, error) {
	if math.IsNaN(lat) || math.IsInf(lat, 0) || lat < -90 || lat > 90 ||
		math.IsNaN(long) || math.IsInf(long, 0) || long < -180 || long > 180 {
		return domain.Message{}, errors.New("MEDIA_INVALID")
	}
	if math.IsNaN(horizontalAccuracy) || math.IsInf(horizontalAccuracy, 0) || horizontalAccuracy < 0 || horizontalAccuracy > 1500 {
		return domain.Message{}, errors.New("MEDIA_INVALID")
	}
	if heading < 0 || heading > maxLiveLocationHeading {
		return domain.Message{}, errors.New("MEDIA_INVALID")
	}
	if proximityRadius < 0 || proximityRadius > maxProximityRadiusMeters {
		return domain.Message{}, errors.New("MEDIA_INVALID")
	}
	stored, err := r.botAPIStoredForEdit(ctx, botID, chatID, messageID)
	if err != nil {
		return domain.Message{}, botAPIMessageError(err)
	}
	if !stored.out {
		return domain.Message{}, errors.New("MESSAGE_AUTHOR_REQUIRED")
	}
	if stored.media == nil || stored.media.Kind != domain.MessageMediaKindGeoLive || stored.media.GeoLive == nil {
		return domain.Message{}, errors.New("MEDIA_INVALID")
	}
	live := stored.media.GeoLive
	next := *live
	next.Geo = domain.MessageGeoPoint{Lat: lat, Long: long, AccuracyRadius: int(horizontalAccuracy)}
	if heading > 0 {
		next.Heading = heading
	}
	if proximityRadius > 0 {
		next.ProximityNotificationRadius = proximityRadius
	}
	media := &domain.MessageMedia{Kind: domain.MessageMediaKindGeoLive, GeoLive: &next}
	return r.botAPIEditMessageWithMedia(ctx, botID, chatID, messageID, media, stored.body, stored.entities, setReplyMarkup, markup)
}

// BotAPIStopMessageLiveLocation expires a live-location message by collapsing
// its remaining share window.
func (r *Router) BotAPIStopMessageLiveLocation(ctx context.Context, botID, chatID int64, messageID int, setReplyMarkup bool, markup *domain.MessageReplyMarkup) (domain.Message, error) {
	stored, err := r.botAPIStoredForEdit(ctx, botID, chatID, messageID)
	if err != nil {
		return domain.Message{}, botAPIMessageError(err)
	}
	if !stored.out {
		return domain.Message{}, errors.New("MESSAGE_AUTHOR_REQUIRED")
	}
	if stored.media == nil || stored.media.Kind != domain.MessageMediaKindGeoLive || stored.media.GeoLive == nil {
		return domain.Message{}, errors.New("MEDIA_INVALID")
	}
	period := int(time.Now().Unix()) - stored.date
	if period < 1 {
		period = 1
	}
	next := *stored.media.GeoLive
	next.Period = period
	media := &domain.MessageMedia{Kind: domain.MessageMediaKindGeoLive, GeoLive: &next}
	return r.botAPIEditMessageWithMedia(ctx, botID, chatID, messageID, media, stored.body, stored.entities, setReplyMarkup, markup)
}

func (r *Router) botAPIStoredForEdit(ctx context.Context, botID, chatID int64, messageID int) (botAPIStoredMessage, error) {
	peer, ok := botAPIPeerFromChatID(chatID)
	if !ok || botID == 0 || messageID <= 0 || messageID > domain.MaxMessageBoxID {
		return botAPIStoredMessage{}, errors.New("CHAT_ID_INVALID")
	}
	stored, err := r.botAPISentMessage(ctx, botID, peer, messageID)
	if err != nil {
		return botAPIStoredMessage{}, botAPIMessageError(err)
	}
	return stored, nil
}

func (r *Router) botAPIEditMessageWithMedia(ctx context.Context, botID, chatID int64, messageID int, media *domain.MessageMedia, caption string, entities []domain.MessageEntity, setReplyMarkup bool, markup *domain.MessageReplyMarkup) (domain.Message, error) {
	if r == nil || botID == 0 {
		return domain.Message{}, errors.New("BOT_INVALID")
	}
	peer, ok := botAPIPeerFromChatID(chatID)
	if !ok {
		return domain.Message{}, errors.New("CHAT_ID_INVALID")
	}
	if messageID <= 0 || messageID > domain.MaxMessageBoxID {
		return domain.Message{}, errors.New("MESSAGE_ID_INVALID")
	}
	if err := r.rejectBotAPIText(ctx, botID, caption); err != nil {
		return domain.Message{}, err
	}
	if setReplyMarkup {
		if err := domain.ValidateReplyMarkup(markup); err != nil {
			return domain.Message{}, replyMarkupErr(err)
		}
		if err := r.validateReplyMarkupForPeer(ctx, botID, peer, markup); err != nil {
			return domain.Message{}, err
		}
	}
	entities = r.augmentBotAPIAutoEntities(caption, entities)
	editDate := int(time.Now().Unix())
	if peer.Type == domain.PeerTypeChannel {
		if r.deps.Channels == nil {
			return domain.Message{}, errors.New("CHAT_ID_INVALID")
		}
		res, err := r.deps.Channels.EditMessage(ctx, botID, domain.EditChannelMessageRequest{
			UserID: botID, ChannelID: peer.ID, ID: messageID,
			Message: caption, Entities: append([]domain.MessageEntity(nil), entities...), Media: media,
			SetReplyMarkup: setReplyMarkup, ReplyMarkup: markup, EditDate: editDate,
		})
		if err != nil {
			return domain.Message{}, botAPIMessageError(err)
		}
		r.enqueueChannelEditMessageFanout(ctx, botID, res)
		return botAPIMessageFromChannel(botID, res.Message), nil
	}
	if r.deps.Messages == nil {
		return domain.Message{}, errors.New("BOT_INVALID")
	}
	res, err := r.deps.Messages.EditMessage(ctx, botID, domain.EditMessageRequest{
		OwnerUserID: botID, Peer: peer, ID: messageID,
		Message: caption, Entities: append([]domain.MessageEntity(nil), entities...), Media: media,
		SetReplyMarkup: setReplyMarkup, ReplyMarkup: markup, EditDate: editDate,
	})
	if err != nil {
		return domain.Message{}, botAPIMessageError(err)
	}
	r.enqueueBotAPIPrivateEditUpdatesAsync(ctx, res)
	self := res.Self()
	if self.Message.ID == 0 {
		return domain.Message{}, errors.New("MESSAGE_ID_INVALID")
	}
	return self.Message, nil
}

// botAPIInlineTarget locates the private or channel message behind a Bot API
// inline_message_id without changing it.
type botAPIInlineTarget struct {
	private   domain.Message
	channel   domain.ChannelMessage
	isPrivate bool
}

func (r *Router) botAPIInlineTarget(ctx context.Context, botID int64, inlineMessageID domain.BotInlineMessageID) (botAPIInlineTarget, bool, error) {
	input := tgInputBotInlineMessageID(inlineMessageID)
	target, found, err := r.privateMessageFromInlineID(ctx, botID, input)
	if err != nil {
		return botAPIInlineTarget{}, false, err
	}
	if found {
		return botAPIInlineTarget{private: target, isPrivate: true}, true, nil
	}
	_, channelTarget, found, err := r.channelMessageFromInlineID(ctx, botID, input)
	if err != nil {
		return botAPIInlineTarget{}, false, err
	}
	if found {
		return botAPIInlineTarget{channel: channelTarget}, true, nil
	}
	return botAPIInlineTarget{}, false, nil
}

func (t botAPIInlineTarget) media() *domain.MessageMedia {
	if t.isPrivate {
		return t.private.Media
	}
	return t.channel.Media
}

func (t botAPIInlineTarget) date() int {
	if t.isPrivate {
		return t.private.Date
	}
	return t.channel.Date
}

func (r *Router) applyBotAPIInlineEdit(ctx context.Context, botID int64, inlineMessageID domain.BotInlineMessageID, target botAPIInlineTarget, req *tg.MessagesEditInlineBotMessageRequest, media *domain.MessageMedia) error {
	req.ID = tgInputBotInlineMessageID(inlineMessageID)
	if target.isPrivate {
		_, err := r.editPrivateInlineBotMessageResolved(ctx, botID, target.private, req, media)
		return err
	}
	_, err := r.editChannelInlineBotMessageResolved(ctx, botID, target.channel, req, media)
	return err
}

// BotAPIEditInlineMessageMedia replaces the media and caption of an inline
// message the bot sent over an inline query.
func (r *Router) BotAPIEditInlineMessageMedia(ctx context.Context, botID int64, inlineMessageID domain.BotInlineMessageID, kind string, file domain.BotAPIFileInput, caption string, entities []domain.MessageEntity, setReplyMarkup bool, markup *domain.MessageReplyMarkup) (bool, error) {
	if r == nil || r.deps.Files == nil || botID == 0 || !r.userIsBot(ctx, botID) {
		return false, errors.New("BOT_INVALID")
	}
	if utf8.RuneCountInString(caption) > domain.MaxEphemeralCaptionLength {
		return false, errors.New("MESSAGE_TOO_LONG")
	}
	if err := r.rejectBotAPIText(ctx, botID, caption); err != nil {
		return false, err
	}
	if err := domain.ValidateReplyMarkup(markup); err != nil {
		return false, replyMarkupErr(err)
	}
	if setReplyMarkup {
		if err := r.prepareTelegramLoginMarkup(ctx, botID, markup); err != nil {
			return false, replyMarkupErr(err)
		}
	}
	target, found, err := r.botAPIInlineTarget(ctx, botID, inlineMessageID)
	if err != nil {
		return false, err
	}
	if !found {
		return false, errors.New("MESSAGE_ID_INVALID")
	}
	media, err := r.botAPIFileMedia(ctx, botID, kind, file)
	if err != nil {
		return false, err
	}
	if !inlineEditMediaAllowed(media) {
		return false, errors.New("MEDIA_INVALID")
	}
	req := &tg.MessagesEditInlineBotMessageRequest{}
	req.SetMessage(caption)
	if entities = r.augmentBotAPIAutoEntities(caption, entities); len(entities) > 0 {
		req.SetEntities(tgMessageEntities(entities))
	}
	if setReplyMarkup {
		req.SetReplyMarkup(tgInlineReplyMarkupOrEmpty(markup))
	}
	if err := r.applyBotAPIInlineEdit(ctx, botID, inlineMessageID, target, req, media); err != nil {
		return false, err
	}
	return true, nil
}

// BotAPIEditInlineMessageLiveLocation updates the coordinates of an inline
// live-location message the bot sent, keeping its share window unless changed.
func (r *Router) BotAPIEditInlineMessageLiveLocation(ctx context.Context, botID int64, inlineMessageID domain.BotInlineMessageID, lat, long, horizontalAccuracy float64, heading, proximityRadius int, setReplyMarkup bool, markup *domain.MessageReplyMarkup) (bool, error) {
	if r == nil || botID == 0 || !r.userIsBot(ctx, botID) {
		return false, errors.New("BOT_INVALID")
	}
	if math.IsNaN(lat) || math.IsInf(lat, 0) || lat < -90 || lat > 90 ||
		math.IsNaN(long) || math.IsInf(long, 0) || long < -180 || long > 180 {
		return false, errors.New("MEDIA_INVALID")
	}
	if math.IsNaN(horizontalAccuracy) || math.IsInf(horizontalAccuracy, 0) || horizontalAccuracy < 0 || horizontalAccuracy > 1500 {
		return false, errors.New("MEDIA_INVALID")
	}
	if heading < 0 || heading > maxLiveLocationHeading {
		return false, errors.New("MEDIA_INVALID")
	}
	if proximityRadius < 0 || proximityRadius > maxProximityRadiusMeters {
		return false, errors.New("MEDIA_INVALID")
	}
	if err := domain.ValidateReplyMarkup(markup); err != nil {
		return false, replyMarkupErr(err)
	}
	if setReplyMarkup {
		if err := r.prepareTelegramLoginMarkup(ctx, botID, markup); err != nil {
			return false, replyMarkupErr(err)
		}
	}
	target, found, err := r.botAPIInlineTarget(ctx, botID, inlineMessageID)
	if err != nil {
		return false, err
	}
	if !found {
		return false, errors.New("MESSAGE_ID_INVALID")
	}
	stored := target.media()
	if stored == nil || stored.Kind != domain.MessageMediaKindGeoLive || stored.GeoLive == nil {
		return false, errors.New("MEDIA_INVALID")
	}
	next := *stored.GeoLive
	next.Geo = domain.MessageGeoPoint{Lat: lat, Long: long, AccuracyRadius: int(horizontalAccuracy)}
	if heading > 0 {
		next.Heading = heading
	}
	if proximityRadius > 0 {
		next.ProximityNotificationRadius = proximityRadius
	}
	media := &domain.MessageMedia{Kind: domain.MessageMediaKindGeoLive, GeoLive: &next}
	req := &tg.MessagesEditInlineBotMessageRequest{}
	if setReplyMarkup {
		req.SetReplyMarkup(tgInlineReplyMarkupOrEmpty(markup))
	}
	if err := r.applyBotAPIInlineEdit(ctx, botID, inlineMessageID, target, req, media); err != nil {
		return false, err
	}
	return true, nil
}

// BotAPIStopInlineMessageLiveLocation expires an inline live-location message
// by collapsing its remaining share window.
func (r *Router) BotAPIStopInlineMessageLiveLocation(ctx context.Context, botID int64, inlineMessageID domain.BotInlineMessageID, setReplyMarkup bool, markup *domain.MessageReplyMarkup) (bool, error) {
	if r == nil || botID == 0 || !r.userIsBot(ctx, botID) {
		return false, errors.New("BOT_INVALID")
	}
	if err := domain.ValidateReplyMarkup(markup); err != nil {
		return false, replyMarkupErr(err)
	}
	if setReplyMarkup {
		if err := r.prepareTelegramLoginMarkup(ctx, botID, markup); err != nil {
			return false, replyMarkupErr(err)
		}
	}
	target, found, err := r.botAPIInlineTarget(ctx, botID, inlineMessageID)
	if err != nil {
		return false, err
	}
	if !found {
		return false, errors.New("MESSAGE_ID_INVALID")
	}
	stored := target.media()
	if stored == nil || stored.Kind != domain.MessageMediaKindGeoLive || stored.GeoLive == nil {
		return false, errors.New("MEDIA_INVALID")
	}
	period := int(time.Now().Unix()) - target.date()
	if period < 1 {
		period = 1
	}
	next := *stored.GeoLive
	next.Period = period
	media := &domain.MessageMedia{Kind: domain.MessageMediaKindGeoLive, GeoLive: &next}
	req := &tg.MessagesEditInlineBotMessageRequest{}
	if setReplyMarkup {
		req.SetReplyMarkup(tgInlineReplyMarkupOrEmpty(markup))
	}
	if err := r.applyBotAPIInlineEdit(ctx, botID, inlineMessageID, target, req, media); err != nil {
		return false, err
	}
	return true, nil
}

// BotAPIEditInlineMessageCaption replaces the caption of an inline message the
// bot sent over an inline query.
func (r *Router) BotAPIEditInlineMessageCaption(ctx context.Context, botID int64, inlineMessageID domain.BotInlineMessageID, caption string, entities []domain.MessageEntity, setReplyMarkup bool, markup *domain.MessageReplyMarkup) (bool, error) {
	if r == nil || botID == 0 || !r.userIsBot(ctx, botID) {
		return false, errors.New("BOT_INVALID")
	}
	if utf8.RuneCountInString(caption) > domain.MaxEphemeralCaptionLength {
		return false, errors.New("MESSAGE_TOO_LONG")
	}
	if err := r.rejectBotAPIText(ctx, botID, caption); err != nil {
		return false, err
	}
	if err := domain.ValidateReplyMarkup(markup); err != nil {
		return false, replyMarkupErr(err)
	}
	if setReplyMarkup {
		if err := r.prepareTelegramLoginMarkup(ctx, botID, markup); err != nil {
			return false, replyMarkupErr(err)
		}
	}
	req := &tg.MessagesEditInlineBotMessageRequest{ID: tgInputBotInlineMessageID(inlineMessageID)}
	req.SetMessage(caption)
	if entities = r.augmentBotAPIAutoEntities(caption, entities); len(entities) > 0 {
		req.SetEntities(tgMessageEntities(entities))
	}
	if setReplyMarkup {
		req.SetReplyMarkup(tgInlineReplyMarkupOrEmpty(markup))
	}
	return r.onMessagesEditInlineBotMessage(WithUserID(ctx, botID), req)
}

// BotAPIEditInlineMessageReplyMarkup changes only the inline keyboard of an
// inline message the bot sent; a nil markup clears it.
func (r *Router) BotAPIEditInlineMessageReplyMarkup(ctx context.Context, botID int64, inlineMessageID domain.BotInlineMessageID, markup *domain.MessageReplyMarkup) (bool, error) {
	if r == nil || botID == 0 || !r.userIsBot(ctx, botID) {
		return false, errors.New("BOT_INVALID")
	}
	if err := domain.ValidateReplyMarkup(markup); err != nil {
		return false, replyMarkupErr(err)
	}
	if err := r.prepareTelegramLoginMarkup(ctx, botID, markup); err != nil {
		return false, replyMarkupErr(err)
	}
	req := &tg.MessagesEditInlineBotMessageRequest{ID: tgInputBotInlineMessageID(inlineMessageID)}
	req.SetReplyMarkup(tgInlineReplyMarkupOrEmpty(markup))
	return r.onMessagesEditInlineBotMessage(WithUserID(ctx, botID), req)
}

func tgInlineReplyMarkupOrEmpty(markup *domain.MessageReplyMarkup) tg.ReplyMarkupClass {
	if wire := tgReplyMarkup(markup); wire != nil {
		return wire
	}
	return &tg.ReplyInlineMarkup{}
}
