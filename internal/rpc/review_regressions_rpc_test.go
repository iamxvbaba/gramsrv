package rpc

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/iamxvbaba/td/clock"
	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tgerr"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest"

	appaccount "telesrv/internal/app/account"
	appchannels "telesrv/internal/app/channels"
	appusers "telesrv/internal/app/users"
	"telesrv/internal/compat/tdesktop"
	"telesrv/internal/domain"
	"telesrv/internal/store/memory"
)

type mutableRPCClock struct {
	now time.Time
}

func (c *mutableRPCClock) Now() time.Time                    { return c.now }
func (c *mutableRPCClock) Timer(d time.Duration) clock.Timer { return clock.System.Timer(d) }
func (c *mutableRPCClock) Ticker(d time.Duration) clock.Ticker {
	return clock.System.Ticker(d)
}

type expiringAuthService struct {
	AuthService
	userID  int64
	found   bool
	expires time.Time
	calls   int
}

func (s *expiringAuthService) UserIDWithExpiry(context.Context, [8]byte) (int64, bool, time.Time, error) {
	s.calls++
	return s.userID, s.found, s.expires, nil
}

func TestRouterAuthCacheHonorsExpiryAndClearsEdgeSession(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	clk := &mutableRPCClock{now: now}
	auth := &expiringAuthService{userID: 42, found: true, expires: now.Add(time.Minute)}
	sessions := &captureSessions{}
	r := New(Config{}, Deps{Auth: auth, Sessions: sessions}, zaptest.NewLogger(t), clk)
	raw := [8]byte{1, 2, 3}
	effective := [8]byte{4, 5, 6}
	ctx := context.Background()

	userID, found, err := r.effectiveUserID(ctx, raw, effective, 7)
	if err != nil || !found || userID != 42 || auth.calls != 1 {
		t.Fatalf("first effectiveUserID = %d,%v,%v calls=%d", userID, found, err, auth.calls)
	}
	if snap := sessions.snapshot(); !snap.userResolved || snap.userID != 42 {
		t.Fatalf("edge session after first auth = %+v, want user 42", snap)
	}
	// Within the 5-minute cache TTL the cached identity is reused.
	if userID, found, err := r.effectiveUserID(ctx, raw, effective, 7); err != nil || !found || userID != 42 || auth.calls != 1 {
		t.Fatalf("cached effectiveUserID = %d,%v,%v calls=%d", userID, found, err, auth.calls)
	}
	// Advance past the auth cache deadline and simulate durable authorization expiry.
	clk.now = now.Add(2 * time.Minute)
	auth.found = false
	userID, found, err = r.effectiveUserID(ctx, raw, effective, 7)
	if err != nil || found || userID != 0 || auth.calls != 2 {
		t.Fatalf("expired effectiveUserID = %d,%v,%v calls=%d, want 0,false,nil / calls=2", userID, found, err, auth.calls)
	}
	if snap := sessions.snapshot(); snap.userResolved && snap.userID == 42 {
		t.Fatalf("edge session still bound after expiry: %+v", snap)
	}
}

func TestRouterSigningSecretsComeFromConfigAndWorkAcrossInstances(t *testing.T) {
	cfg := Config{StatsTokenSecret: "stats-shared-secret", ContactTokenSecret: "contact-shared-secret"}
	r1 := New(cfg, Deps{}, zap.NewNop(), clock.System)
	r2 := New(cfg, Deps{}, zap.NewNop(), clock.System)
	other := New(Config{StatsTokenSecret: "other", ContactTokenSecret: "other"}, Deps{}, zap.NewNop(), clock.System)
	now := int(time.Now().Unix())

	claim := statsGraphTokenClaim{Kind: statsTokenKindBroadcast, ViewerUserID: 11, ChannelID: 22, Graph: "views"}
	token := r1.signStatsGraphToken(claim, now+60)
	if token == "" {
		t.Fatal("stats token signing returned empty")
	}
	if got, ok := r2.parseStatsGraphToken(token, now); !ok || got.ChannelID != 22 || got.ViewerUserID != 11 {
		t.Fatalf("peer instance stats parse = %+v,%v; want claim", got, ok)
	}
	if _, ok := other.parseStatsGraphToken(token, now); ok {
		t.Fatal("different stats secret accepted token")
	}

	contactToken, err := r1.signContactToken(33, int64(now)+60)
	if err != nil {
		t.Fatalf("signContactToken: %v", err)
	}
	if id, err := r2.verifyContactToken(contactToken, int64(now)); err != nil || id != 33 {
		t.Fatalf("peer instance contact verify = %d,%v; want 33", id, err)
	}
	if _, err := other.verifyContactToken(contactToken, int64(now)); err == nil {
		t.Fatal("different contact secret accepted token")
	}
}

func TestResolveContactTokenUsesViewerIndependentAdminLookup(t *testing.T) {
	ctx := context.Background()
	userStore := memory.NewUserStore()
	target, err := userStore.Create(ctx, domain.User{AccessHash: 71, Phone: "15550007101", FirstName: "Target"})
	if err != nil {
		t.Fatalf("create target: %v", err)
	}
	r := New(Config{ContactTokenSecret: "contact-secret"}, Deps{Users: appusers.NewService(userStore)}, zaptest.NewLogger(t), clock.System)
	token, err := r.signContactToken(target.ID, r.clock.Now().Unix()+60)
	if err != nil {
		t.Fatalf("sign contact token: %v", err)
	}
	got, found, err := r.ResolveContactToken(ctx, token)
	if err != nil || !found || got != target.ID {
		t.Fatalf("ResolveContactToken = %d,%v,%v; want %d,true,nil", got, found, err, target.ID)
	}
}

func TestReadFeaturedStickersClearsUnreadState(t *testing.T) {
	r := featuredStickerRouter(t)
	ctx := WithUserID(context.Background(), 1000000001)
	first, err := r.onMessagesGetFeaturedStickers(ctx, 0)
	if err != nil {
		t.Fatalf("getFeaturedStickers: %v", err)
	}
	full, ok := first.(*tg.MessagesFeaturedStickers)
	if !ok {
		t.Fatalf("getFeaturedStickers = %T, want *tg.MessagesFeaturedStickers", first)
	}
	if len(full.Unread) == 0 || len(full.Unread) != len(full.Sets) {
		t.Fatalf("initial unread = %v sets=%d, want every visible set unread", full.Unread, len(full.Sets))
	}
	if ok, err := r.onMessagesReadFeaturedStickers(ctx, full.Unread); err != nil || !ok {
		t.Fatalf("readFeaturedStickers = %v,%v; want true,nil", ok, err)
	}
	second, err := r.onMessagesGetFeaturedStickers(ctx, full.Hash)
	if err != nil {
		t.Fatalf("getFeaturedStickers after read: %v", err)
	}
	after, ok := second.(*tg.MessagesFeaturedStickers)
	if !ok {
		t.Fatalf("getFeaturedStickers after read = %T, want modified *tg.MessagesFeaturedStickers", second)
	}
	if len(after.Unread) != 0 || after.Hash == full.Hash {
		t.Fatalf("after read unread=%v hash=%d (old=%d), want empty and changed hash", after.Unread, after.Hash, full.Hash)
	}
	third, err := r.onMessagesGetFeaturedStickers(ctx, after.Hash)
	if err != nil {
		t.Fatalf("getFeaturedStickers cached: %v", err)
	}
	if _, ok := third.(*tg.MessagesFeaturedStickersNotModified); !ok {
		t.Fatalf("cached getFeaturedStickers = %T, want NotModified", third)
	}
	if _, err := r.onMessagesReadFeaturedStickers(ctx, []int64{0}); !tgerr.Is(err, "INPUT_REQUEST_INVALID") {
		t.Fatalf("invalid featured sticker id err = %v, want INPUT_REQUEST_INVALID", err)
	}
}

func TestGetRichMessageChannelHonorsFrozenParticipantGate(t *testing.T) {
	const (
		userID     = int64(1001)
		channelID  = int64(20)
		accessHash = int64(20020)
	)
	provider := &frozenGateFreezeProvider{freeze: frozenGateActiveState(userID), found: true}
	r := New(Config{}, Deps{
		AccountFreeze: provider,
		Channels: frozenGateChannels{views: map[int64]domain.ChannelView{
			channelID: {
				Channel: domain.Channel{ID: channelID, AccessHash: accessHash},
				Self:    domain.ChannelMember{UserID: userID, Status: domain.ChannelMemberLeft},
			},
		}},
	}, zaptest.NewLogger(t), clock.System)
	_, err := r.onMessagesGetRichMessage(WithUserID(context.Background(), userID), &tg.MessagesGetRichMessageRequest{
		Peer: &tg.InputPeerChannel{ChannelID: channelID, AccessHash: accessHash},
		ID:   1,
	})
	if !tgerr.Is(err, "FROZEN_PARTICIPANT_MISSING") {
		t.Fatalf("getRichMessage frozen preview err = %v, want FROZEN_PARTICIPANT_MISSING", err)
	}
}

func TestInviteImporterSearchWiresMemoryUserStoreThroughRouter(t *testing.T) {
	ctx := context.Background()
	userStore := memory.NewUserStore()
	owner, err := userStore.Create(ctx, domain.User{AccessHash: 91, Phone: "15550009101", FirstName: "Owner"})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	joiner, err := userStore.Create(ctx, domain.User{AccessHash: 92, Phone: "15550009102", FirstName: "SearchableJoiner"})
	if err != nil {
		t.Fatalf("create joiner: %v", err)
	}
	r := New(Config{}, Deps{
		Users:    appusers.NewService(userStore),
		Channels: appchannels.NewService(memory.NewChannelStore()),
	}, zaptest.NewLogger(t), clock.System)
	ownerCtx := WithUserID(ctx, owner.ID)
	created, err := r.onMessagesCreateChat(ownerCtx, &tg.MessagesCreateChatRequest{Title: "Importer Search Group"})
	if err != nil {
		t.Fatalf("create chat: %v", err)
	}
	channel := created.Updates.(*tg.Updates).Chats[0].(*tg.Channel)
	peer := &tg.InputPeerChannel{ChannelID: channel.ID, AccessHash: channel.AccessHash}
	exported, err := r.onMessagesExportChatInvite(ownerCtx, &tg.MessagesExportChatInviteRequest{Peer: peer, Title: "search"})
	if err != nil {
		t.Fatalf("export invite: %v", err)
	}
	link := exported.(*tg.ChatInviteExported).Link
	hash := strings.TrimPrefix(link, "https://telesrv.net/+")
	if _, err := r.onMessagesImportChatInvite(WithUserID(ctx, joiner.ID), hash); err != nil {
		t.Fatalf("import invite: %v", err)
	}
	req := &tg.MessagesGetChatInviteImportersRequest{
		Peer:  peer,
		Limit: 10,
	}
	req.SetQ("searchable")
	list, err := r.onMessagesGetChatInviteImporters(ownerCtx, req)
	if err != nil {
		t.Fatalf("get invite importers query: %v", err)
	}
	if list.Count != 1 || len(list.Importers) != 1 || list.Importers[0].UserID != joiner.ID {
		t.Fatalf("searched importers = %+v, want joiner %d", list, joiner.ID)
	}
}

func TestAccountAutoSaveRejectsUnknownPeerAndOverflow(t *testing.T) {
	ctx := context.Background()
	passwordStore := memory.NewPasswordStore()
	userStore := memory.NewUserStore()
	owner, err := userStore.Create(ctx, domain.User{AccessHash: 81, Phone: "15550008101", FirstName: "Owner"})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	r := New(Config{}, Deps{
		Users:   appusers.NewService(userStore),
		Account: appaccount.NewService(passwordStore, appaccount.WithAccountSettings(passwordStore)),
	}, zaptest.NewLogger(t), clock.System)
	ownerCtx := WithUserID(ctx, owner.ID)

	unknown := &tg.AccountSaveAutoSaveSettingsRequest{Settings: tg.AutoSaveSettings{Photos: true}}
	unknown.SetPeer(&tg.InputPeerUser{UserID: 999999999, AccessHash: 999999999})
	if _, err := r.onAccountSaveAutoSaveSettings(ownerCtx, unknown); !tgerr.Is(err, "PEER_ID_INVALID") {
		t.Fatalf("unknown auto-save peer err = %v, want PEER_ID_INVALID", err)
	}

	for i := 0; i < domain.MaxAutoSaveExceptions; i++ {
		target, err := userStore.Create(ctx, domain.User{AccessHash: int64(1000 + i), Phone: fmt.Sprintf("1555%07d", i), FirstName: "Target"})
		if err != nil {
			t.Fatalf("create target %d: %v", i, err)
		}
		req := &tg.AccountSaveAutoSaveSettingsRequest{Settings: tg.AutoSaveSettings{Videos: true}}
		req.SetPeer(&tg.InputPeerUser{UserID: target.ID, AccessHash: target.AccessHash})
		if ok, err := r.onAccountSaveAutoSaveSettings(ownerCtx, req); err != nil || !ok {
			t.Fatalf("save exception %d = %v,%v", i, ok, err)
		}
	}
	extra, err := userStore.Create(ctx, domain.User{AccessHash: 4242, Phone: "15550004242", FirstName: "Extra"})
	if err != nil {
		t.Fatalf("create extra target: %v", err)
	}
	overflow := &tg.AccountSaveAutoSaveSettingsRequest{Settings: tg.AutoSaveSettings{Videos: true}}
	overflow.SetPeer(&tg.InputPeerUser{UserID: extra.ID, AccessHash: extra.AccessHash})
	if _, err := r.onAccountSaveAutoSaveSettings(ownerCtx, overflow); !tgerr.Is(err, "LIMIT_INVALID") {
		t.Fatalf("overflow auto-save exception err = %v, want LIMIT_INVALID", err)
	}
}

func TestAccountWallpaperSavedOverridesAndCreatorFlag(t *testing.T) {
	ctx := context.Background()
	files := &fakeFiles{
		docs:   map[int64]domain.Document{888: {ID: 888, AccessHash: 8, DCID: 2, MimeType: "image/jpeg", Size: 10}},
		photos: map[int64]domain.Photo{},
	}
	passwords := memory.NewPasswordStore()
	svc := appaccount.NewService(passwords, appaccount.WithAccountAppearance(passwords))
	r := New(Config{}, Deps{Account: svc, Files: files}, zaptest.NewLogger(t), clock.System)
	ownerCtx := WithUserID(ctx, 1002001)
	otherCtx := WithUserID(ctx, 1002002)

	uploadReq := &tg.AccountUploadWallPaperRequest{MimeType: "image/jpeg"}
	uploadReq.File = &tg.InputFile{ID: 61, Parts: 1, Name: "wall.jpg"}
	uploaded, err := r.onAccountUploadWallPaper(ownerCtx, uploadReq)
	if err != nil {
		t.Fatalf("uploadWallPaper: %v", err)
	}
	wall := uploaded.(*tg.WallPaper)
	if !wall.Creator {
		t.Fatal("upload response should mark creator=true for the uploader")
	}
	viewed, err := r.onAccountGetWallPaper(otherCtx, &tg.AccountGetWallPaperRequest{
		Wallpaper: &tg.InputWallPaperSlug{Slug: wall.Slug},
	})
	if err != nil {
		t.Fatalf("getWallPaper as other viewer: %v", err)
	}
	if got := viewed.(*tg.WallPaper); got.Creator {
		t.Fatal("custom wallpaper must not be marked creator for another viewer")
	}

	catalog := tdesktop.WallPapers(0).(*tg.AccountWallPapers)
	var (
		catalogInput tg.InputWallPaperClass
		catalogRef   domain.AccountWallPaperRef
	)
	for _, item := range catalog.Wallpapers {
		value, ok := item.(*tg.WallPaper)
		if !ok || value.ID == 0 || value.AccessHash == 0 {
			continue
		}
		catalogInput = &tg.InputWallPaper{ID: value.ID, AccessHash: value.AccessHash}
		catalogRef, _ = wallPaperRefFromTG(item)
		break
	}
	if catalogInput == nil {
		t.Fatal("default wallpaper catalog has no file wallpaper")
	}
	color := 0x123456
	settings := domain.AccountWallPaperSettings{Blur: true, BackgroundColor: &color}
	if err := svc.SaveWallPaper(ownerCtx, 1002001, catalogRef, settings, false); err != nil {
		t.Fatalf("SaveWallPaper override: %v", err)
	}
	resolved, err := r.onAccountGetWallPaper(ownerCtx, &tg.AccountGetWallPaperRequest{Wallpaper: catalogInput})
	if err != nil {
		t.Fatalf("getWallPaper catalog saved: %v", err)
	}
	if got := resolved.(*tg.WallPaper); !wallpaperSettingsMatch(got, true, &color) {
		t.Fatalf("getWallPaper settings = %+v, want saved blur/color override", got)
	}
	list, err := r.onAccountGetWallPapers(ownerCtx, 0)
	if err != nil {
		t.Fatalf("getWallPapers: %v", err)
	}
	gotList := list.(*tg.AccountWallPapers)
	matched := 0
	for _, item := range gotList.Wallpapers {
		value, ok := item.(*tg.WallPaper)
		if !ok || value.ID != catalogRef.ID {
			continue
		}
		matched++
		if !wallpaperSettingsMatch(value, true, &color) {
			t.Fatalf("getWallPapers catalog override = %+v, want saved settings", value)
		}
	}
	if matched != 1 {
		t.Fatalf("catalog wallpaper occurrences = %d, want 1 (replaced, not duplicated)", matched)
	}
	if notModified, err := r.onAccountGetWallPapers(ownerCtx, gotList.Hash); err != nil {
		t.Fatalf("cached getWallPapers: %v", err)
	} else if _, ok := notModified.(*tg.AccountWallPapersNotModified); !ok {
		t.Fatalf("cached getWallPapers = %T, want NotModified", notModified)
	}
}

func wallpaperSettingsMatch(wall *tg.WallPaper, blur bool, color *int) bool {
	if wall == nil {
		return false
	}
	settings, ok := wall.GetSettings()
	if !ok || settings.Blur != blur {
		return false
	}
	gotColor, ok := settings.GetBackgroundColor()
	return ok && color != nil && gotColor == *color
}

func TestGetUnreadPollVotesScansBeyondFirstHistoryPage(t *testing.T) {
	ctx := context.Background()
	r, owner, friend := newMediaTestRouter(t)
	ownerPeer := &tg.InputPeerUser{UserID: friend.ID, AccessHash: friend.AccessHash}
	friendPeer := &tg.InputPeerUser{UserID: owner.ID, AccessHash: owner.AccessHash}
	pollMessage := sendTestPoll(t, r, owner.ID, ownerPeer, 9001, nil)
	for i := 0; i < 105; i++ {
		if _, err := r.onMessagesSendMessage(WithUserID(ctx, owner.ID), &tg.MessagesSendMessageRequest{
			Peer: ownerPeer, Message: fmt.Sprintf("noise %d", i), RandomID: int64(9100 + i),
		}); err != nil {
			t.Fatalf("send noise %d: %v", i, err)
		}
	}
	if _, err := r.onMessagesSendVote(WithUserID(ctx, friend.ID), &tg.MessagesSendVoteRequest{
		Peer: friendPeer, MsgID: pollMessage.ID, Options: [][]byte{{1}},
	}); err != nil {
		t.Fatalf("vote poll: %v", err)
	}
	unread, err := r.onMessagesGetUnreadPollVotes(WithUserID(ctx, owner.ID), &tg.MessagesGetUnreadPollVotesRequest{
		Peer: ownerPeer, Limit: 10,
	})
	if err != nil {
		t.Fatalf("getUnreadPollVotes: %v", err)
	}
	page, ok := unread.(*tg.MessagesMessages)
	if !ok || len(page.Messages) != 1 {
		t.Fatalf("unread poll page = %T %+v, want one poll message beyond first page", unread, unread)
	}
	got, ok := page.Messages[0].(*tg.Message)
	if !ok || got.ID != pollMessage.ID {
		t.Fatalf("unread poll message = %T %+v, want poll id %d", page.Messages[0], page.Messages[0], pollMessage.ID)
	}
}

func TestBotAPISetMessageReactionRejectsOverLimit(t *testing.T) {
	fixture := newBotAPIReceiveFixture(t, false)
	sent, err := fixture.router.BotAPISendMessage(fixture.ctx, fixture.bot.ID, fixture.owner.ID, "react", nil, nil, false, false, 0)
	if err != nil {
		t.Fatalf("BotAPISendMessage: %v", err)
	}
	reactions := []domain.MessageReaction{
		{Type: domain.MessageReactionEmoji, Emoticon: "\U0001f44d"},
		{Type: domain.MessageReactionEmoji, Emoticon: "\U0001f525"},
	}
	if err := fixture.router.BotAPISetMessageReaction(fixture.ctx, fixture.bot.ID, fixture.owner.ID, sent.ID, reactions, false); err == nil || !strings.Contains(err.Error(), "REACTIONS_TOO_MANY") {
		t.Fatalf("over-limit Bot API reaction err = %v, want REACTIONS_TOO_MANY", err)
	}
}
