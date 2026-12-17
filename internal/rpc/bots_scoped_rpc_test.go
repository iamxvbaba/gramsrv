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
	r, svc, users, owner, manager := newBotRPCTestRouter(t)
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
	if _, err := svc.AllowSendMessage(ctx, other.ID, manager.ID, true); err != nil {
		t.Fatalf("allow other -> bot relationship: %v", err)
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

func TestUserFullBotCommandsResolveLanguageAndScopePerResponse(t *testing.T) {
	ctx := context.Background()
	r, svc, users, owner, bot := newBotRPCTestRouter(t)
	other, err := users.Create(ctx, domain.User{AccessHash: 5299, Phone: "15550005299", FirstName: "Other"})
	if err != nil {
		t.Fatalf("create other: %v", err)
	}
	if _, err := svc.SetBotCommands(ctx, bot.ID, []domain.BotCommand{{Command: "start", Description: "default"}}); err != nil {
		t.Fatalf("set default: %v", err)
	}
	ownerPeer := domain.Peer{Type: domain.PeerTypeUser, ID: owner.ID}
	if _, err := svc.SetBotCommandsForScope(ctx, bot.ID, domain.BotCommandScope{
		Kind: domain.BotCommandScopeKindPeerUser, Peer: ownerPeer, UserID: owner.ID, LangCode: "en",
	}, []domain.BotCommand{{Command: "member_en", Description: "member en"}}); err != nil {
		t.Fatalf("set owner en commands: %v", err)
	}
	if _, err := svc.SetBotCommandsForScope(ctx, bot.ID, domain.BotCommandScope{
		Kind: domain.BotCommandScopeKindPeerUser, Peer: ownerPeer, UserID: owner.ID, LangCode: "ru",
	}, []domain.BotCommand{{Command: "member_ru", Description: "member ru"}}); err != nil {
		t.Fatalf("set owner ru commands: %v", err)
	}
	if _, err := svc.SetBotCommandsForScope(ctx, bot.ID, domain.BotCommandScope{
		Kind: domain.BotCommandScopeKindUsers, LangCode: "en",
	}, []domain.BotCommand{{Command: "private_en", Description: "private en"}}); err != nil {
		t.Fatalf("set private en commands: %v", err)
	}
	input := &tg.InputUser{UserID: bot.ID, AccessHash: bot.AccessHash}
	ownerEn := WithClientInfo(WithUserID(ctx, owner.ID), ClientInfo{LangCode: "en", SystemLangCode: "en"})
	ownerRu := WithClientInfo(WithUserID(ctx, owner.ID), ClientInfo{LangCode: "ru", SystemLangCode: "ru"})
	otherEn := WithClientInfo(WithUserID(ctx, other.ID), ClientInfo{LangCode: "en", SystemLangCode: "en"})

	commandFrom := func(commandCtx context.Context) string {
		full, err := r.onUsersGetFullUser(commandCtx, input)
		if err != nil {
			t.Fatalf("getFullUser: %v", err)
		}
		info, ok := full.FullUser.GetBotInfo()
		if !ok || len(info.Commands) != 1 {
			t.Fatalf("bot info commands = %+v, want one command", info.Commands)
		}
		return info.Commands[0].Command
	}
	if got := commandFrom(ownerEn); got != "member_en" {
		t.Fatalf("owner en command = %q, want member_en", got)
	}
	if got := commandFrom(ownerRu); got != "member_ru" {
		t.Fatalf("cached owner ru command = %q, want member_ru", got)
	}
	if got := commandFrom(otherEn); got != "private_en" {
		t.Fatalf("other private en command = %q, want private_en", got)
	}
	otherRu := WithClientInfo(WithUserID(ctx, other.ID), ClientInfo{LangCode: "fr", SystemLangCode: "fr"})
	if got := commandFrom(otherRu); got != "start" {
		t.Fatalf("other default fallback command = %q, want start", got)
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
