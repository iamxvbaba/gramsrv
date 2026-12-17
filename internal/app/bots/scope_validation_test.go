package bots

import (
	"context"
	"testing"

	"telesrv/internal/domain"
	"telesrv/internal/store/memory"
)

func TestSetBotCommandsForScopeValidatesPeerExistence(t *testing.T) {
	svc, users, _, _ := newTestService(t)
	owner := newOwner(t, users, "+2005")
	target := newOwner(t, users, "+2006")
	bot := makeBot(t, svc, owner, "Scope Peer Bot", "scope_peer_test_bot")
	ctx := context.Background()
	commands := []domain.BotCommand{{Command: "start", Description: "start"}}

	missing := domain.BotCommandScope{Kind: domain.BotCommandScopeKindPeer, Peer: domain.Peer{Type: domain.PeerTypeUser, ID: 999999999}}
	if _, err := svc.SetBotCommandsForScope(ctx, bot.ID, missing, commands); err != domain.ErrBotCommandInvalid {
		t.Fatalf("unknown peer scope err = %v, want ErrBotCommandInvalid", err)
	}
	valid := domain.BotCommandScope{Kind: domain.BotCommandScopeKindPeer, Peer: domain.Peer{Type: domain.PeerTypeUser, ID: target.ID}}
	if _, err := svc.SetBotCommandsForScope(ctx, bot.ID, valid, commands); err != domain.ErrBotCommandInvalid {
		t.Fatalf("unrelated peer scope err = %v, want ErrBotCommandInvalid", err)
	}
	if _, err := svc.AllowSendMessage(ctx, target.ID, bot.ID, true); err != nil {
		t.Fatalf("allow bot send message: %v", err)
	}
	if _, err := svc.SetBotCommandsForScope(ctx, bot.ID, valid, commands); err != nil {
		t.Fatalf("related peer scope err = %v", err)
	}
	invalidLang := domain.BotCommandScope{Kind: domain.BotCommandScopeKindDefault, LangCode: "en/us"}
	if _, err := svc.SetBotCommandsForScope(ctx, bot.ID, invalidLang, commands); err != domain.ErrBotCommandInvalid {
		t.Fatalf("invalid language code scope err = %v, want ErrBotCommandInvalid", err)
	}
}

func TestSetBotCommandsForScopeChannelPeerUserRequiresChannelMembership(t *testing.T) {
	ctx := context.Background()
	users := memory.NewUserStore()
	botStore := memory.NewBotStore(users)
	messages := memory.NewMessageStore(memory.NewDialogStore())
	channelStore := memory.NewChannelStore()
	svc := NewService(users, botStore, messages, WithPublicChannelUsernameResolver(channelStore))
	owner := newOwner(t, users, "+2007")
	member := newOwner(t, users, "+2008")
	outsider := newOwner(t, users, "+2009")
	bot := makeBot(t, svc, owner, "Scope Channel Bot", "scope_channel_test_bot")

	if _, err := svc.AllowSendMessage(ctx, outsider.ID, bot.ID, true); err != nil {
		t.Fatalf("allow outsider private relationship: %v", err)
	}
	created, err := channelStore.CreateChannel(ctx, domain.CreateChannelRequest{
		CreatorUserID: owner.ID, Title: "Scope Channel", Megagroup: true,
		MemberUserIDs: []int64{member.ID, bot.ID}, Date: 1000,
	})
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	channelPeer := domain.Peer{Type: domain.PeerTypeChannel, ID: created.Channel.ID}
	commands := []domain.BotCommand{{Command: "start", Description: "start"}}
	memberScope := domain.BotCommandScope{
		Kind: domain.BotCommandScopeKindPeerUser, Peer: channelPeer, UserID: member.ID,
	}
	if _, err := svc.SetBotCommandsForScope(ctx, bot.ID, memberScope, commands); err != nil {
		t.Fatalf("channel member without private relationship rejected: %v", err)
	}
	outsiderScope := memberScope
	outsiderScope.UserID = outsider.ID
	if _, err := svc.SetBotCommandsForScope(ctx, bot.ID, outsiderScope, commands); err != domain.ErrBotCommandInvalid {
		t.Fatalf("non-member with private relationship err = %v, want ErrBotCommandInvalid", err)
	}
	notJoined, err := channelStore.CreateChannel(ctx, domain.CreateChannelRequest{
		CreatorUserID: owner.ID, Title: "Bot Not Joined", Megagroup: true,
		MemberUserIDs: []int64{member.ID}, Date: 1001,
	})
	if err != nil {
		t.Fatalf("create second channel: %v", err)
	}
	unjoinedScope := memberScope
	unjoinedScope.Peer = domain.Peer{Type: domain.PeerTypeChannel, ID: notJoined.Channel.ID}
	if _, err := svc.SetBotCommandsForScope(ctx, bot.ID, unjoinedScope, commands); err != domain.ErrBotCommandInvalid {
		t.Fatalf("bot absent from channel err = %v, want ErrBotCommandInvalid", err)
	}
}
