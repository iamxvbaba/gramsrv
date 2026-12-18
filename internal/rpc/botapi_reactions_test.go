package rpc

import (
	"strings"
	"testing"

	"telesrv/internal/domain"
)

func TestBotAPISetMessageReactionPrivateAndChannel(t *testing.T) {
	fixture := newBotAPIReceiveFixture(t, false)
	// React to a message the bot sent in its private chat with the owner.
	sent, err := fixture.router.BotAPISendMessage(fixture.ctx, fixture.bot.ID, fixture.owner.ID, "react to me", nil, nil, false, false, 0)
	if err != nil {
		t.Fatalf("BotAPISendMessage: %v", err)
	}
	emoji := domain.MessageReaction{Type: domain.MessageReactionEmoji, Emoticon: "\U0001f44d"}
	if err := fixture.router.BotAPISetMessageReaction(fixture.ctx, fixture.bot.ID, fixture.owner.ID, sent.ID, []domain.MessageReaction{emoji}, true); err != nil {
		t.Fatalf("BotAPISetMessageReaction private: %v", err)
	}
	privateRes, err := fixture.messages.GetMessageReactions(fixture.ctx, fixture.bot.ID, domain.PrivateMessageReactionsRequest{
		OwnerUserID: fixture.bot.ID,
		Peer:        domain.Peer{Type: domain.PeerTypeUser, ID: fixture.owner.ID},
		IDs:         []int{sent.ID},
	})
	if err != nil {
		t.Fatalf("GetMessageReactions private: %v", err)
	}
	if len(privateRes.Reactions.Results) != 1 || privateRes.Reactions.Results[0].Reaction.Key() != emoji.Key() || privateRes.Reactions.Results[0].Count != 1 {
		t.Fatalf("private reactions = %+v, want one chosen reaction", privateRes.Reactions)
	}
	if err := fixture.router.BotAPISetMessageReaction(fixture.ctx, fixture.bot.ID, fixture.owner.ID, sent.ID, nil, false); err != nil {
		t.Fatalf("clear bot reaction: %v", err)
	}
	privateRes, err = fixture.messages.GetMessageReactions(fixture.ctx, fixture.bot.ID, domain.PrivateMessageReactionsRequest{
		OwnerUserID: fixture.bot.ID,
		Peer:        domain.Peer{Type: domain.PeerTypeUser, ID: fixture.owner.ID},
		IDs:         []int{sent.ID},
	})
	if err != nil {
		t.Fatalf("GetMessageReactions after clear: %v", err)
	}
	if len(privateRes.Reactions.Results) != 0 {
		t.Fatalf("private reactions after clear = %+v, want none", privateRes.Reactions)
	}

	// React in a megagroup the bot belongs to.
	chatID := -botAPIChannelChatIDBase - fixture.channel.ID
	channelMessage, err := fixture.router.BotAPISendMessage(fixture.ctx, fixture.bot.ID, chatID, "group post", nil, nil, false, false, 0)
	if err != nil {
		t.Fatalf("BotAPISendMessage channel: %v", err)
	}
	if err := fixture.router.BotAPISetMessageReaction(fixture.ctx, fixture.bot.ID, chatID, channelMessage.ID, []domain.MessageReaction{emoji}, false); err != nil {
		t.Fatalf("BotAPISetMessageReaction channel: %v", err)
	}
	history, err := fixture.channels.GetHistory(fixture.ctx, fixture.owner.ID, domain.ChannelHistoryFilter{ChannelID: fixture.channel.ID, Limit: 1})
	if err != nil || len(history.Messages) != 1 {
		t.Fatalf("channel history = %+v err=%v", history.Messages, err)
	}
	reactions := history.Messages[0].Reactions
	if reactions == nil || len(reactions.Results) != 1 || reactions.Results[0].Reaction.Key() != emoji.Key() || reactions.Results[0].Count != 1 {
		t.Fatalf("channel reactions = %+v", reactions)
	}

	if err := fixture.router.BotAPISetMessageReaction(fixture.ctx, fixture.bot.ID, chatID, channelMessage.ID, []domain.MessageReaction{{Type: domain.MessageReactionEmoji}}, false); err == nil || !strings.Contains(err.Error(), "REACTION_INVALID") {
		t.Fatalf("invalid reaction err = %v, want REACTION_INVALID", err)
	}
	if err := fixture.router.BotAPISetMessageReaction(fixture.ctx, fixture.bot.ID, -botAPIChannelChatIDBase-999999, channelMessage.ID, []domain.MessageReaction{emoji}, false); err == nil || !strings.Contains(err.Error(), "CHAT_ID_INVALID") {
		t.Fatalf("foreign channel err = %v, want CHAT_ID_INVALID", err)
	}
	if err := fixture.router.BotAPISetMessageReaction(fixture.ctx, fixture.bot.ID, fixture.owner.ID, 999999, []domain.MessageReaction{emoji}, false); err == nil || !strings.Contains(err.Error(), "MESSAGE_ID_INVALID") {
		t.Fatalf("missing message err = %v, want MESSAGE_ID_INVALID", err)
	}
}
