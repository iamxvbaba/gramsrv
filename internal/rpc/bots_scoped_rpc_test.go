package rpc

import (
	"context"
	"strings"
	"testing"

	"github.com/iamxvbaba/td/tg"

	"telesrv/internal/domain"
)

func TestBotsScopedCommandsAndMenuButtonRPC(t *testing.T) {
	ctx := context.Background()
	r, _, users, owner, manager := newBotRPCTestRouter(t)
	other, err := users.Create(ctx, domain.User{AccessHash: 5199, Phone: "15550005199", FirstName: "Other"})
	if err != nil {
		t.Fatalf("create other: %v", err)
	}
	botCtx := WithUserID(ctx, manager.ID)

	if ok, err := r.onBotsSetBotCommands(botCtx, &tg.BotsSetBotCommandsRequest{
		Scope:    &tg.BotCommandScopeDefault{},
		Commands: []tg.BotCommand{{Command: "start", Description: "default"}},
	}); err != nil || !ok {
		t.Fatalf("set default commands = %v,%v", ok, err)
	}
	if ok, err := r.onBotsSetBotCommands(botCtx, &tg.BotsSetBotCommandsRequest{
		Scope:    &tg.BotCommandScopeChats{},
		LangCode: "RU",
		Commands: []tg.BotCommand{{Command: "group", Description: "group only"}},
	}); err != nil || !ok {
		t.Fatalf("set chats commands = %v,%v", ok, err)
	}
	if ok, err := r.onBotsSetBotCommands(botCtx, &tg.BotsSetBotCommandsRequest{
		Scope: &tg.BotCommandScopePeerUser{
			Peer:   &tg.InputPeerUser{UserID: owner.ID, AccessHash: owner.AccessHash},
			UserID: &tg.InputUser{UserID: other.ID, AccessHash: other.AccessHash},
		},
		LangCode: "en",
		Commands: []tg.BotCommand{{Command: "member", Description: "member only"}},
	}); err != nil || !ok {
		t.Fatalf("set peer-user commands = %v,%v", ok, err)
	}
	got, err := r.onBotsGetBotCommands(botCtx, &tg.BotsGetBotCommandsRequest{
		Scope: &tg.BotCommandScopeChats{}, LangCode: "ru",
	})
	if err != nil || len(got) != 1 || got[0].Command != "group" {
		t.Fatalf("get chats commands = %+v,%v", got, err)
	}
	got, err = r.onBotsGetBotCommands(botCtx, &tg.BotsGetBotCommandsRequest{
		Scope: &tg.BotCommandScopePeerUser{
			Peer:   &tg.InputPeerUser{UserID: owner.ID, AccessHash: owner.AccessHash},
			UserID: &tg.InputUser{UserID: other.ID, AccessHash: other.AccessHash},
		},
		LangCode: "EN",
	})
	if err != nil || len(got) != 1 || got[0].Command != "member" {
		t.Fatalf("get peer-user commands = %+v,%v", got, err)
	}
	// Resetting a scope leaves the default bucket intact.
	if ok, err := r.onBotsResetBotCommands(botCtx, &tg.BotsResetBotCommandsRequest{
		Scope: &tg.BotCommandScopeChats{}, LangCode: "ru",
	}); err != nil || !ok {
		t.Fatalf("reset chats commands = %v,%v", ok, err)
	}
	if got, err := r.onBotsGetBotCommands(botCtx, &tg.BotsGetBotCommandsRequest{
		Scope: &tg.BotCommandScopeChats{}, LangCode: "ru",
	}); err != nil || len(got) != 0 {
		t.Fatalf("chats after reset = %+v,%v", got, err)
	}
	if got, err := r.onBotsGetBotCommands(botCtx, &tg.BotsGetBotCommandsRequest{Scope: &tg.BotCommandScopeDefault{}}); err != nil || len(got) != 1 || got[0].Command != "start" {
		t.Fatalf("default after reset = %+v,%v", got, err)
	}
	// Invalid scope/peer fails closed instead of silently overwriting default.
	if _, err := r.onBotsGetBotCommands(botCtx, &tg.BotsGetBotCommandsRequest{Scope: &tg.BotCommandScopePeer{}}); err == nil || !strings.Contains(err.Error(), "PEER_ID_INVALID") {
		t.Fatalf("invalid peer scope err = %v", err)
	}

	global := &tg.BotsSetBotMenuButtonRequest{
		UserID: &tg.InputUserEmpty{},
		Button: &tg.BotMenuButton{Text: "Global", URL: "https://example.test/global"},
	}
	if ok, err := r.onBotsSetBotMenuButton(botCtx, global); err != nil || !ok {
		t.Fatalf("set global menu = %v,%v", ok, err)
	}
	if !strings.Contains(tgButtonURL(t, r, botCtx, &tg.InputUserEmpty{}), "https://example.test/global") {
		t.Fatal("global menu button not returned")
	}
	if ok, err := r.onBotsSetBotMenuButton(botCtx, &tg.BotsSetBotMenuButtonRequest{
		UserID: &tg.InputUser{UserID: owner.ID, AccessHash: owner.AccessHash},
		Button: &tg.BotMenuButtonCommands{},
	}); err != nil || !ok {
		t.Fatalf("set per-user menu = %v,%v", ok, err)
	}
	if _, ok := tgButtonClass(t, r, botCtx, &tg.InputUser{UserID: owner.ID, AccessHash: owner.AccessHash}).(*tg.BotMenuButtonCommands); !ok {
		t.Fatal("per-user menu button not returned")
	}
	// userFull.bot_info resolves the override per viewer.
	botUser, found, err := users.ByID(ctx, manager.ID)
	if err != nil || !found {
		t.Fatalf("bot user: %v,%v", found, err)
	}
	ownerInfo := r.tgBotInfo(WithUserID(ctx, owner.ID), botUser)
	if mb, ok := ownerInfo.GetMenuButton(); !ok {
		t.Fatal("owner bot info missing menu button")
	} else if _, ok := mb.(*tg.BotMenuButtonCommands); !ok {
		t.Fatalf("owner menu button = %T, want commands", mb)
	}
	otherInfo := r.tgBotInfo(WithUserID(ctx, other.ID), botUser)
	if mb, ok := otherInfo.GetMenuButton(); !ok {
		t.Fatal("other bot info missing menu button")
	} else if btn, ok := mb.(*tg.BotMenuButton); !ok || btn.URL != "https://example.test/global" {
		t.Fatalf("other menu button = %#v, want global webview", mb)
	}
}

func tgButtonClass(t *testing.T, r *Router, botCtx context.Context, target tg.InputUserClass) tg.BotMenuButtonClass {
	t.Helper()
	got, err := r.onBotsGetBotMenuButton(botCtx, target)
	if err != nil {
		t.Fatalf("get bot menu button: %v", err)
	}
	return got
}

func tgButtonURL(t *testing.T, r *Router, botCtx context.Context, target tg.InputUserClass) string {
	t.Helper()
	btn, ok := tgButtonClass(t, r, botCtx, target).(*tg.BotMenuButton)
	if !ok {
		t.Fatalf("menu button = %T, want webview", tgButtonClass(t, r, botCtx, target))
	}
	return btn.URL
}

func TestBotsScopedMenuButtonDrivesWebViewPerViewer(t *testing.T) {
	ctx := context.Background()
	f := newInlineBotRPCTestFixture(t)
	ownerCtx := WithUserID(ctx, f.owner.ID)
	if _, err := f.bots.SetBotMenuButton(ctx, f.bot.ID, domain.BotMenuButton{
		Type: domain.BotMenuButtonWebView, Text: "Global", URL: "https://example.test/global-menu",
	}); err != nil {
		t.Fatalf("set global menu: %v", err)
	}
	if _, err := f.bots.SetBotMenuButtonForUser(ctx, f.bot.ID, f.owner.ID, domain.BotMenuButton{
		Type: domain.BotMenuButtonCommands,
	}); err != nil {
		t.Fatalf("set owner override: %v", err)
	}
	req := &tg.MessagesRequestWebViewRequest{FromBotMenu: true, Peer: inputPeerUser(f.bot), Bot: inputUser(f.bot), Platform: "tdesktop"}
	if _, err := f.router.onMessagesRequestWebView(ownerCtx, req); err == nil || !strings.Contains(err.Error(), "BOT_WEBVIEW_DISABLED") {
		t.Fatalf("owner from-menu webview err = %v, want BOT_WEBVIEW_DISABLED", err)
	}
	peerCtx := WithUserID(ctx, f.peer.ID)
	got, err := f.router.onMessagesRequestWebView(peerCtx, &tg.MessagesRequestWebViewRequest{
		FromBotMenu: true, Peer: inputPeerUser(f.bot), Bot: inputUser(f.bot), Platform: "tdesktop",
	})
	if err != nil {
		t.Fatalf("other from-menu webview: %v", err)
	}
	if !strings.HasPrefix(got.URL, "https://example.test/global-menu?") {
		t.Fatalf("other webview url = %q", got.URL)
	}
}
