package rpc

import (
	"context"
	"errors"

	"telesrv/internal/domain"
)

// BotAPISetMessageReaction implements Bot API setMessageReaction over the same
// private/channel reaction path as messages.sendReaction. An empty reaction
// slice removes the bot's reaction.
func (r *Router) BotAPISetMessageReaction(ctx context.Context, botID, chatID int64, messageID int, reactions []domain.MessageReaction, big bool) error {
	if r == nil || botID == 0 || r.deps.Users == nil {
		return errors.New("BOT_INVALID")
	}
	if messageID <= 0 || messageID > domain.MaxMessageBoxID {
		return messageIDInvalidErr()
	}
	peer, ok := botAPIPeerFromChatID(chatID)
	if !ok || peer.ID <= 0 || (peer.Type == domain.PeerTypeUser && peer.ID == botID) {
		return errors.New("CHAT_ID_INVALID")
	}
	bot, found, err := r.deps.Users.ByID(ctx, botID, botID)
	if err != nil {
		return err
	}
	if !found || !bot.Bot {
		return errors.New("BOT_INVALID")
	}
	if len(reactions) > maxReactionVector {
		return errors.New("REACTION_INVALID")
	}
	validated := make([]domain.MessageReaction, 0, len(reactions))
	seen := make(map[string]struct{}, len(reactions))
	for _, reaction := range reactions {
		if !reaction.Valid() {
			return reactionInvalidErr()
		}
		key := reaction.Key()
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		validated = append(validated, reaction)
	}
	if len(validated) > domain.MessageReactionsUserMax(r.viewerPremium(ctx, botID)) {
		return errors.New("REACTIONS_TOO_MANY")
	}
	switch peer.Type {
	case domain.PeerTypeChannel:
		if r.deps.Channels == nil {
			return errors.New("CHAT_ID_INVALID")
		}
		if _, err := r.deps.Channels.GetChannel(ctx, botID, peer.ID); err != nil {
			return botAPIChatError(err)
		}
	case domain.PeerTypeUser:
		if r.deps.Messages == nil {
			return errors.New("BOT_INVALID")
		}
		if _, found, err := r.deps.Users.ByID(ctx, botID, peer.ID); err != nil {
			return err
		} else if !found {
			return errors.New("CHAT_ID_INVALID")
		}
	default:
		return errors.New("CHAT_ID_INVALID")
	}
	_, err = r.sendMessageReactions(ctx, botID, peer, messageID, validated, big, true, false)
	return err
}
