package rpc

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/iamxvbaba/td/clock"
	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tgerr"
	"github.com/iamxvbaba/td/tlprofile"
	"go.uber.org/zap/zaptest"

	botsapp "telesrv/internal/app/bots"
	appusers "telesrv/internal/app/users"
	"telesrv/internal/domain"
	"telesrv/internal/store/memory"
)

// newBotSettingsTestRouter builds a router with an owner, its managed bot, a
// second unrelated user and the in-memory widget store, plus a session sink.
func newBotSettingsTestRouter(t *testing.T) (r *Router, svc *botsapp.Service, owner, bot, outsider, nonBot domain.User, sessions *captureSessions) {
	t.Helper()
	ctx := context.Background()
	users := memory.NewUserStore()
	botStore := memory.NewBotStore(users)
	dialogs := memory.NewDialogStore()
	messages := memory.NewMessageStore(dialogs)
	svc = botsapp.NewService(users, botStore, messages)

	owner, err := users.Create(ctx, domain.User{AccessHash: 6001, Phone: "15550006001", FirstName: "Owner"})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	outsider, err = users.Create(ctx, domain.User{AccessHash: 6002, Phone: "15550006002", FirstName: "Outsider"})
	if err != nil {
		t.Fatalf("create outsider: %v", err)
	}
	nonBot, err = users.Create(ctx, domain.User{AccessHash: 6003, Phone: "15550006003", FirstName: "Human"})
	if err != nil {
		t.Fatalf("create human: %v", err)
	}
	bot, _, err = svc.CreateBot(ctx, owner.ID, "Profile Widget Bot", "profile_widget_bot")
	if err != nil {
		t.Fatalf("create bot: %v", err)
	}

	sessions = &captureSessions{}
	r = New(Config{}, Deps{
		Users:    appusers.NewService(users),
		Bots:     svc,
		Sessions: sessions,
	}, zaptest.NewLogger(t), clock.System)
	r.deps.Widgets = memory.NewWidgetStore()
	return r, svc, owner, bot, outsider, nonBot, sessions
}

func TestBotsSetBotSettingsRoundTrip(t *testing.T) {
	r, svc, owner, bot, _, _, _ := newBotSettingsTestRouter(t)
	ctx := WithUserID(context.Background(), owner.ID)

	req := &tg.BotsSetBotSettingsRequest{}
	req.SetBot(inputUser(bot))
	req.SetInlineMode(true)
	req.SetInlinePlaceholder("Search inline")
	req.SetInlineGeo(true)
	req.SetInlineFeedback(50)
	req.SetNochats(true)
	req.SetChatHistory(true)
	req.SetBusiness(true)
	req.SetCanManageBots(true)
	req.SetGuestchat(true)
	req.SetGuard(true)
	req.SetForumView(true)
	req.SetForumCanManageTopics(true)
	req.SetForumSidebar(true)
	req.SetBotToBotCommunicationMode(true)
	req.SetCallbackMode("callback-data")

	out, err := r.onBotsSetBotSettings(ctx, req)
	if err != nil {
		t.Fatalf("setBotSettings: %v", err)
	}
	user, ok := out.(*tg.User)
	if !ok {
		t.Fatalf("result = %T, want *tg.User", out)
	}
	if !user.Bot || user.ID != bot.ID {
		t.Fatalf("result user = %+v, want the bot", user)
	}
	if !user.GetBotBusiness() || !user.GetBotCanManageBots() || !user.GetBotGuestchat() ||
		!user.GetBotGuard() || !user.GetBotForumView() || !user.GetBotForumCanManageTopics() ||
		!user.GetBotForumSidebar() {
		t.Fatalf("capability flags not projected: %+v", user)
	}
	if v, ok := user.GetBotInlinePlaceholder(); !ok || v != "Search inline" {
		t.Fatalf("inline placeholder = %q,%v", v, ok)
	}

	stored, found, err := svc.BotInfo(context.Background(), bot.ID)
	if err != nil || !found {
		t.Fatalf("bot info: found=%v err=%v", found, err)
	}
	if !stored.InlineMode || !stored.InlineGeo || stored.InlineFeedback != 50 || !stored.Nochats ||
		!stored.ChatHistory || !stored.Business || !stored.CanManageBots || !stored.Guestchat ||
		!stored.Guard || !stored.ForumView || !stored.ForumCanManageTopics || !stored.ForumSidebar ||
		!stored.BotToBotCommunicationMode || stored.CallbackMode != "callback-data" ||
		stored.InlinePlaceholder != "Search inline" {
		t.Fatalf("stored profile = %+v", stored)
	}

	// Clearing a capability bit must actually remove it from the projection.
	clearReq := &tg.BotsSetBotSettingsRequest{}
	clearReq.SetBot(inputUser(bot))
	clearReq.SetBusiness(false)
	clearReq.SetGuestchat(false)
	out, err = r.onBotsSetBotSettings(ctx, clearReq)
	if err != nil {
		t.Fatalf("clear setBotSettings: %v", err)
	}
	cleared := out.(*tg.User)
	if cleared.GetBotBusiness() || cleared.GetBotGuestchat() {
		t.Fatalf("cleared flags still set: %+v", cleared)
	}
}

// A freshly created bot advertises bot_business: the Layer 235
// profile-authoritative projection keeps the pre-Layer-235 default (every
// non-system bot) until bots.setBotSettings explicitly clears it.
func TestBotsDefaultBusinessFlag(t *testing.T) {
	r, _, _, bot, _, _, _ := newBotSettingsTestRouter(t)
	user := r.withBotProfileFlags(context.Background(), r.tgUser(bot))
	if !user.GetBotBusiness() {
		t.Fatal("freshly created bot did not advertise bot_business")
	}
}

func TestBotsSetBotSettingsSelfTarget(t *testing.T) {
	r, _, _, bot, _, _, _ := newBotSettingsTestRouter(t)
	// The bot itself, no bot parameter: the caller must be a bot.
	ctx := WithUserID(context.Background(), bot.ID)
	req := &tg.BotsSetBotSettingsRequest{}
	req.SetGuard(true)
	out, err := r.onBotsSetBotSettings(ctx, req)
	if err != nil {
		t.Fatalf("self setBotSettings: %v", err)
	}
	user, ok := out.(*tg.User)
	if !ok {
		t.Fatalf("result = %T", out)
	}
	if !user.Self || !user.GetBotGuard() {
		t.Fatalf("self result = %+v, want self with guard", user)
	}
}

func TestBotsSetBotSettingsOwnerOnly(t *testing.T) {
	r, _, _, bot, outsider, nonBot, _ := newBotSettingsTestRouter(t)

	req := &tg.BotsSetBotSettingsRequest{}
	req.SetBot(inputUser(bot))
	req.SetGuard(true)
	if _, err := r.onBotsSetBotSettings(WithUserID(context.Background(), outsider.ID), req); !tgerr.Is(err, "BOT_INVALID") {
		t.Fatalf("non-owner err = %v, want BOT_INVALID", err)
	}
	// A caller that is not a bot and supplies no target: USER_BOT_INVALID.
	noTarget := &tg.BotsSetBotSettingsRequest{}
	noTarget.SetGuard(true)
	if _, err := r.onBotsSetBotSettings(WithUserID(context.Background(), nonBot.ID), noTarget); !tgerr.Is(err, "USER_BOT_INVALID") {
		t.Fatalf("non-bot caller err = %v, want USER_BOT_INVALID", err)
	}
}

func TestBotsSetBotSettingsPlaceholderBound(t *testing.T) {
	r, svc, owner, bot, _, _, _ := newBotSettingsTestRouter(t)
	ctx := WithUserID(context.Background(), owner.ID)
	overlong := strings.Repeat("x", domain.MaxBotInlinePlaceholderLen+1)

	req := &tg.BotsSetBotSettingsRequest{}
	req.SetBot(inputUser(bot))
	req.SetInlinePlaceholder(overlong)
	if _, err := r.onBotsSetBotSettings(ctx, req); !tgerr.Is(err, "BOT_INLINE_PLACEHOLDER_INVALID") {
		t.Fatalf("overlong placeholder err = %v, want BOT_INLINE_PLACEHOLDER_INVALID", err)
	}
	stored, found, err := svc.BotInfo(context.Background(), bot.ID)
	if err != nil || !found {
		t.Fatalf("bot info: found=%v err=%v", found, err)
	}
	if stored.InlinePlaceholder == overlong {
		t.Fatal("overlong placeholder was stored")
	}
}

func TestBotProfileWidgetPublicDataRoundTrip(t *testing.T) {
	r, _, _, bot, _, _, _ := newBotSettingsTestRouter(t)
	botCtx := WithUserID(context.Background(), bot.ID)

	edit := &tg.BotsEditProfileWidgetDataRequest{PublicData: "hello widget"}
	edit.SetCacheTime(120)
	if ok, err := r.onBotsEditProfileWidgetData(botCtx, edit); err != nil || !ok {
		t.Fatalf("editProfileWidgetData = %v,%v, want true,nil", ok, err)
	}

	viewerCtx := WithUserID(context.Background(), bot.ID)
	got, err := r.onBotsGetProfileWidgetPublicData(viewerCtx, &tg.BotsGetProfileWidgetPublicDataRequest{Bot: inputUser(bot)})
	if err != nil {
		t.Fatalf("getProfileWidgetPublicData: %v", err)
	}
	data, ok := got.(*tg.MessagesWidgetPublicData)
	if !ok {
		t.Fatalf("result = %T, want *tg.MessagesWidgetPublicData", got)
	}
	if data.Data != "hello widget" || data.Hash != domain.WidgetDataHash("hello widget") || data.Period != 120 {
		t.Fatalf("widget public data = %+v", data)
	}

	notModified, err := r.onBotsGetProfileWidgetPublicData(viewerCtx, &tg.BotsGetProfileWidgetPublicDataRequest{
		Bot: inputUser(bot), Hash: data.Hash,
	})
	if err != nil {
		t.Fatalf("getProfileWidgetPublicData (hash): %v", err)
	}
	nm, ok := notModified.(*tg.MessagesWidgetPublicDataNotModified)
	if !ok {
		t.Fatalf("hash result = %T, want *tg.MessagesWidgetPublicDataNotModified", notModified)
	}
	if nm.Period != 120 {
		t.Fatalf("not-modified period = %d", nm.Period)
	}
}

func TestBotProfileWidgetChatDataIsolation(t *testing.T) {
	r, _, _, bot, outsider, _, _ := newBotSettingsTestRouter(t)
	ctx := context.Background()
	if ok, err := r.onBotsEditProfileWidgetData(WithUserID(ctx, bot.ID), &tg.BotsEditProfileWidgetDataRequest{PublicData: "shared"}); err != nil || !ok {
		t.Fatalf("edit widget: %v,%v", ok, err)
	}

	chatReq := &tg.BotsEditProfileWidgetChatDataRequest{
		UserID:   inputUser(outsider),
		ChatData: "for-outsider",
	}
	if ok, err := r.onBotsEditProfileWidgetChatData(WithUserID(ctx, bot.ID), chatReq); err != nil || !ok {
		t.Fatalf("edit chat data: %v,%v", ok, err)
	}

	widget, ok := r.profileWidgetForViewer(ctx, outsider.ID, bot.ID)
	if !ok {
		t.Fatal("outsider widget missing")
	}
	if data, has := widget.GetChatData(); !has || data != "for-outsider" {
		t.Fatalf("outsider chat data = %q,%v", data, has)
	}
	unrelated, ok := r.profileWidgetForViewer(ctx, 999999, bot.ID)
	if !ok {
		t.Fatal("unrelated viewer missing widget")
	}
	if _, hasChat := unrelated.GetChatData(); hasChat {
		t.Fatalf("unrelated viewer saw chat data: %+v", unrelated)
	}
}

// A bot must present the peer's real access hash: an AccessHash of 0 would let
// it write chat data for, and push an update to, any guessed user id.
func TestBotProfileWidgetChatDataRejectsZeroAccessHash(t *testing.T) {
	r, _, _, bot, outsider, _, _ := newBotSettingsTestRouter(t)
	ctx := context.Background()
	req := &tg.BotsEditProfileWidgetChatDataRequest{
		UserID:   &tg.InputUser{UserID: outsider.ID, AccessHash: 0},
		ChatData: "spoofed",
	}
	if ok, err := r.onBotsEditProfileWidgetChatData(WithUserID(ctx, bot.ID), req); ok || err == nil {
		t.Fatalf("zero access hash accepted: ok=%v err=%v", ok, err)
	}
}

// The capability bits must be projected at the response boundary
// (applyBotOwnership), not only on the presence/monoforum paths: otherwise the
// same bot's badge flips between vectors.
func TestApplyBotOwnershipAppliesCapabilityFlags(t *testing.T) {
	r, _, owner, bot, _, _, _ := newBotSettingsTestRouter(t)
	// The package-level tgUser (used by dialogs/contacts vectors) does not apply
	// the profile; the overlay must.
	user := tgUser(bot)
	if user.GetBotBusiness() {
		t.Fatal("tgUser pre-set bot_business; the overlay test would not prove anything")
	}
	r.applyBotOwnership(context.Background(), owner.ID, []tg.UserClass{user})
	if !user.GetBotBusiness() {
		t.Fatal("applyBotOwnership did not project bot_business from the stored profile")
	}
}

func TestBotProfileWidgetQueryAnswerEmission(t *testing.T) {
	r, _, _, bot, outsider, _, sessions := newBotSettingsTestRouter(t)
	ctx := context.Background()
	if ok, err := r.onBotsEditProfileWidgetData(WithUserID(ctx, bot.ID), &tg.BotsEditProfileWidgetDataRequest{PublicData: "queryable"}); err != nil || !ok {
		t.Fatalf("edit widget: %v,%v", ok, err)
	}

	type answer struct {
		res *tg.MessagesBotWidgetQueryAnswer
		err error
	}
	done := make(chan answer, 1)
	go func() {
		res, err := r.onBotsGetProfileWidgetQueryAnswer(WithUserID(ctx, outsider.ID), &tg.BotsGetProfileWidgetQueryAnswerRequest{
			Bot:       inputUser(bot),
			QueryType: &tg.WidgetQueryTypeData{},
			Data:      []byte("ping"),
		})
		done <- answer{res: res, err: err}
	}()

	// Wait for the query update to reach the bot's sessions.
	queryID := waitBotProfileQueryUpdate(t, sessions)
	answerReq := &tg.MessagesSetBotWidgetQueryAnswerRequest{QueryID: queryID}
	answerReq.SetResult("pong")
	if _, err := r.onMessagesSetBotWidgetQueryAnswer(WithUserID(ctx, bot.ID), answerReq); err != nil {
		t.Fatalf("setBotWidgetQueryAnswer: %v", err)
	}

	select {
	case got := <-done:
		if got.err != nil {
			t.Fatalf("getProfileWidgetQueryAnswer: %v", got.err)
		}
		if got.res.Result != "pong" {
			t.Fatalf("answer = %+v, want pong", got.res)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("profile widget query answer did not complete")
	}
}

func waitBotProfileQueryUpdate(t *testing.T, sessions *captureSessions) int64 {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if msg := sessions.lastUserPush(); msg != nil {
			if updates, ok := msg.(*tg.Updates); ok {
				for _, u := range updates.Updates {
					if q, ok := u.(*tg.UpdateBotProfileWidgetQuery); ok {
						return q.QueryID
					}
				}
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("profile widget query update was not pushed")
	return 0
}

func TestUserFullCarriesBotProfileWidget(t *testing.T) {
	r, _, _, bot, outsider, _, _ := newBotSettingsTestRouter(t)
	ctx := WithUserID(context.Background(), outsider.ID)
	if ok, err := r.onBotsEditProfileWidgetData(WithUserID(context.Background(), bot.ID), &tg.BotsEditProfileWidgetDataRequest{PublicData: "profile-data"}); err != nil || !ok {
		t.Fatalf("edit widget: %v,%v", ok, err)
	}
	chatReq := &tg.BotsEditProfileWidgetChatDataRequest{UserID: inputUser(outsider), ChatData: "outsider-chat"}
	if ok, err := r.onBotsEditProfileWidgetChatData(WithUserID(context.Background(), bot.ID), chatReq); err != nil || !ok {
		t.Fatalf("edit chat data: %v,%v", ok, err)
	}

	res, err := r.onUsersGetFullUser(ctx, inputUser(bot))
	if err != nil {
		t.Fatalf("onUsersGetFullUser: %v", err)
	}
	widget, ok := res.FullUser.GetBotProfileWidget()
	if !ok {
		t.Fatalf("userFull has no bot_profile_widget: %+v", res.FullUser)
	}
	if data, ok := widget.GetPublicData(); !ok || data != "profile-data" {
		t.Fatalf("public data = %q,%v", data, ok)
	}
	if !widget.GetCanQuery() {
		t.Fatalf("widget not queryable: %+v", widget)
	}
	if chat, ok := widget.GetChatData(); !ok || chat != "outsider-chat" {
		t.Fatalf("chat data = %q,%v", chat, ok)
	}
}

func TestBotProfileWidgetCanonicalRegistration(t *testing.T) {
	r := New(Config{}, Deps{}, zaptest.NewLogger(t), clock.System)
	methods := []tlprofile.SemanticID{
		tlprofile.SemanticMethodBotsSetBotSettings,
		tlprofile.SemanticMethodBotsEditProfileWidgetData,
		tlprofile.SemanticMethodBotsEditProfileWidgetChatData,
		tlprofile.SemanticMethodBotsGetProfileWidgetPublicData,
		tlprofile.SemanticMethodBotsGetProfileWidgetQueryAnswer,
	}
	for _, method := range methods {
		if !r.dispatcher.Has(method) {
			t.Fatalf("profile-widget method %#016x not registered", uint64(method))
		}
	}
}
