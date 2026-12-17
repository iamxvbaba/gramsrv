package bots

import (
	"context"
	"testing"

	"telesrv/internal/domain"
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
