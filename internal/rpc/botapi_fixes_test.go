package rpc

import (
	"context"
	"strings"
	"testing"

	"github.com/iamxvbaba/td/clock"
	"go.uber.org/zap/zaptest"

	appbots "telesrv/internal/app/bots"
	appchannels "telesrv/internal/app/channels"
	appmessages "telesrv/internal/app/messages"
	appusers "telesrv/internal/app/users"
	"telesrv/internal/domain"
	"telesrv/internal/store/memory"
)

type botAPIFixFixture struct {
	ctx          context.Context
	owner        domain.User
	bot          domain.User
	channel      domain.Channel
	router       *Router
	channels     *appchannels.Service
	messages     *appmessages.Service
	files        *fakeFiles
	userStore    *memory.UserStore
	channelStore *memory.ChannelStore
	sessions     *captureSessions
}

func newBotAPIFixFixture(t *testing.T, withChannel bool) botAPIFixFixture {
	t.Helper()
	ctx := context.Background()
	users := memory.NewUserStore()
	owner, err := users.Create(ctx, domain.User{AccessHash: 1001, Phone: "15550009101", FirstName: "Owner"})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	dialogs := memory.NewDialogStore()
	polls := memory.NewPollStore()
	messageStore := memory.NewMessageStore(dialogs)
	messageStore.AttachPollStore(polls)
	botStore := memory.NewBotStore(users)
	bot, _, err := botStore.CreateBotAccount(ctx, domain.User{AccessHash: 2001, FirstName: "FixBot", Username: "FixBot"}, domain.BotProfile{
		OwnerUserID: owner.ID, TokenSecret: "secret", ChatHistory: true,
	})
	if err != nil {
		t.Fatalf("create bot: %v", err)
	}
	botService := appbots.NewService(users, botStore, messageStore)
	channelStore := memory.NewChannelStore()
	channelStore.AttachPollStore(polls)
	channelsService := appchannels.NewService(channelStore, appchannels.WithBotProfileResolver(botService))
	messagesService := appmessages.NewService(messageStore, dialogs)
	files := &fakeFiles{}
	sessions := &captureSessions{channelMembers: map[int64][]int64{}}
	router := New(Config{}, Deps{
		Users:    appusers.NewService(users),
		Messages: messagesService,
		Channels: channelsService,
		Bots:     botService,
		Files:    files,
		Polls:    polls,
		Sessions: sessions,
	}, zaptest.NewLogger(t), clock.System)
	f := botAPIFixFixture{
		ctx: ctx, owner: owner, bot: bot, router: router,
		channels: channelsService, messages: messagesService, files: files,
		userStore: users, channelStore: channelStore, sessions: sessions,
	}
	if withChannel {
		created, err := channelsService.CreateMegagroupFromCreateChat(ctx, owner.ID, domain.CreateChannelRequest{
			Title: "ForumGroup", MemberUserIDs: []int64{bot.ID}, Date: 10,
		})
		if err != nil {
			t.Fatalf("create megagroup: %v", err)
		}
		f.channel = created.Channel
	}
	return f
}

func botAPIChannelIDForTest(channelID int64) int64 {
	return -1000000000000 - channelID
}

func TestBotAPIEditMessageLiveLocationOnTextMessageDoesNotPanic(t *testing.T) {
	fixture := newBotAPIFixFixture(t, false)
	sent, err := fixture.messages.SendPrivateText(fixture.ctx, fixture.bot.ID, domain.SendPrivateTextRequest{
		SenderUserID: fixture.bot.ID, RecipientUserID: fixture.owner.ID, RandomID: 55501, Message: "plain text", Date: 300,
	})
	if err != nil {
		t.Fatalf("send text: %v", err)
	}
	_, err = fixture.router.BotAPIEditMessageLiveLocation(fixture.ctx, fixture.bot.ID, fixture.owner.ID, sent.SenderMessage.ID, 1, 2, 0, 0, 0, false, nil)
	if err == nil || err.Error() != "MEDIA_INVALID" {
		t.Fatalf("edit live location on text = %v, want MEDIA_INVALID", err)
	}
}

func TestBotAPISendMediaGroupRoutesDocumentKinds(t *testing.T) {
	fixture := newBotAPIFixFixture(t, false)
	items := []domain.BotAPIMediaGroupItem{
		{Kind: "video", File: domain.BotAPIFileInput{Bytes: []byte("mp4"), MimeType: "video/mp4", FileName: "a.mp4"}},
		{Kind: "animation", File: domain.BotAPIFileInput{Bytes: []byte("gif"), MimeType: "image/gif", FileName: "a.gif"}},
		{Kind: "audio", File: domain.BotAPIFileInput{Bytes: []byte("mp3"), MimeType: "audio/mpeg", FileName: "a.mp3"}},
	}
	messages, err := fixture.router.BotAPISendMediaGroup(fixture.ctx, fixture.bot.ID, fixture.owner.ID, items, false, false, 0, 0)
	if err != nil {
		t.Fatalf("sendMediaGroup video/animation/audio: %v", err)
	}
	if len(messages) != 3 {
		t.Fatalf("messages = %d, want 3", len(messages))
	}
	for i, msg := range messages {
		if msg.Media == nil || msg.Media.Kind != domain.MessageMediaKindDocument || msg.Media.Document == nil {
			t.Fatalf("message %d media = %+v, want document", i, msg.Media)
		}
	}
}

func TestBotAPIPollOpenPeriodAndCloseDateValidation(t *testing.T) {
	fixture := newBotAPIFixFixture(t, false)
	msg, err := fixture.router.BotAPISendPoll(fixture.ctx, fixture.bot.ID, fixture.owner.ID, domain.BotAPIPollInput{
		Question: "Q", Answers: []domain.BotAPIPollAnswer{{Text: "A"}, {Text: "B"}}, Anonymous: true, OpenPeriod: 30,
	}, false, false, 0, 0)
	if err != nil {
		t.Fatalf("sendPoll: %v", err)
	}
	if msg.Media == nil || msg.Media.Poll == nil || msg.Media.Poll.CloseDate <= msg.Date {
		t.Fatalf("open_period poll close_date not materialized: media=%+v", msg.Media)
	}
	if msg.Media.Poll.CloseDate-msg.Date != 30 {
		t.Fatalf("close_date delta = %d, want 30", msg.Media.Poll.CloseDate-msg.Date)
	}
	// A close_date in the past is rejected.
	if _, err := fixture.router.BotAPISendPoll(fixture.ctx, fixture.bot.ID, fixture.owner.ID, domain.BotAPIPollInput{
		Question: "Q", Answers: []domain.BotAPIPollAnswer{{Text: "A"}, {Text: "B"}}, Anonymous: true, CloseDate: 1,
	}, false, false, 0, 0); err == nil || err.Error() != "POLL_INVALID" {
		t.Fatalf("past close_date err = %v, want POLL_INVALID", err)
	}
	// Explanation on a regular poll is rejected.
	if _, err := fixture.router.BotAPISendPoll(fixture.ctx, fixture.bot.ID, fixture.owner.ID, domain.BotAPIPollInput{
		Question: "Q", Answers: []domain.BotAPIPollAnswer{{Text: "A"}, {Text: "B"}}, Anonymous: true, Explanation: "nope",
	}, false, false, 0, 0); err == nil || err.Error() != "POLL_INVALID" {
		t.Fatalf("regular explanation err = %v, want POLL_INVALID", err)
	}
}

type recordingPollUpdates struct {
	UpdatesService
	recorded []domain.Message
}

func (r *recordingPollUpdates) RecordMessagePoll(_ context.Context, _ [8]byte, _ int64, msg domain.Message) (domain.UpdateEvent, domain.UpdateState, error) {
	r.recorded = append(r.recorded, msg)
	return domain.UpdateEvent{}, domain.UpdateState{}, nil
}

func TestBotAPIStopPollNotifiesClients(t *testing.T) {
	fixture := newBotAPIFixFixture(t, false)
	msg, err := fixture.router.BotAPISendPoll(fixture.ctx, fixture.bot.ID, fixture.owner.ID, domain.BotAPIPollInput{
		Question: "Q", Answers: []domain.BotAPIPollAnswer{{Text: "A"}, {Text: "B"}}, Anonymous: true,
	}, false, false, 0, 0)
	if err != nil {
		t.Fatalf("sendPoll: %v", err)
	}
	recorder := &recordingPollUpdates{}
	fixture.router.deps.Updates = recorder
	before := len(fixture.sessions.pushedUserIDs())
	poll, err := fixture.router.BotAPIStopPoll(fixture.ctx, fixture.bot.ID, fixture.owner.ID, msg.ID)
	if err != nil || !poll.Closed {
		t.Fatalf("stopPoll = %+v err=%v", poll, err)
	}
	after := fixture.sessions.pushedUserIDs()
	if len(after) <= before {
		t.Fatalf("stopPoll did not push a poll update to clients (before=%d after=%d)", before, len(after))
	}
	if len(recorder.recorded) == 0 {
		t.Fatal("stopPoll did not record durable message_poll events")
	}
}

func TestBotAPILiveLocationAuthorshipAndErrors(t *testing.T) {
	fixture := newBotAPIFixFixture(t, true)
	if _, err := fixture.channels.EditAdmin(fixture.ctx, fixture.owner.ID, domain.EditChannelAdminRequest{
		UserID: fixture.owner.ID, ChannelID: fixture.channel.ID, MemberID: fixture.bot.ID,
		AdminRights: domain.ChannelAdminRights{EditMessages: true},
	}); err != nil {
		t.Fatalf("promote bot: %v", err)
	}
	ownerLive, err := fixture.channels.SendMessage(fixture.ctx, fixture.owner.ID, domain.SendChannelMessageRequest{
		UserID: fixture.owner.ID, ChannelID: fixture.channel.ID, RandomID: 78001, Date: 17,
		Media: &domain.MessageMedia{Kind: domain.MessageMediaKindGeoLive, GeoLive: &domain.MessageGeoLive{Geo: domain.MessageGeoPoint{Lat: 1, Long: 2}, Period: 900}},
	})
	if err != nil {
		t.Fatalf("send owner live location: %v", err)
	}
	chatID := botAPIChannelIDForTest(fixture.channel.ID)
	if _, err := fixture.router.BotAPIEditMessageLiveLocation(fixture.ctx, fixture.bot.ID, chatID, ownerLive.Message.ID, 3, 4, 0, 0, 0, false, nil); err == nil || err.Error() != "MESSAGE_AUTHOR_REQUIRED" {
		t.Fatalf("edit foreign live location (msg id %d) = %v, want MESSAGE_AUTHOR_REQUIRED", ownerLive.Message.ID, err)
	}
	if _, err := fixture.router.BotAPIStopMessageLiveLocation(fixture.ctx, fixture.bot.ID, chatID, ownerLive.Message.ID, false, nil); err == nil || err.Error() != "MESSAGE_AUTHOR_REQUIRED" {
		t.Fatalf("stop foreign live location = %v, want MESSAGE_AUTHOR_REQUIRED", err)
	}
	if _, err := fixture.router.BotAPIEditMessageLiveLocation(fixture.ctx, fixture.bot.ID, chatID, 99999, 3, 4, 0, 0, 0, false, nil); err == nil || err.Error() != "MESSAGE_ID_INVALID" {
		t.Fatalf("edit missing live location = %v, want MESSAGE_ID_INVALID", err)
	}
	if _, err := fixture.router.BotAPIEditMessageLiveLocation(fixture.ctx, fixture.bot.ID, botAPIChannelIDForTest(999999), 1, 3, 4, 0, 0, 0, false, nil); err == nil || err.Error() != "CHAT_ID_INVALID" {
		t.Fatalf("edit live location invalid channel = %v, want CHAT_ID_INVALID", err)
	}
}

func TestBotAPIGeneralForumTopicRenameVisibleOnRead(t *testing.T) {
	fixture := newBotAPIFixFixture(t, true)
	if _, err := fixture.channels.SetForum(fixture.ctx, fixture.owner.ID, fixture.channel.ID, true, false); err != nil {
		t.Fatalf("set forum: %v", err)
	}
	if _, err := fixture.channels.EditAdmin(fixture.ctx, fixture.owner.ID, domain.EditChannelAdminRequest{
		UserID: fixture.owner.ID, ChannelID: fixture.channel.ID, MemberID: fixture.bot.ID,
		AdminRights: domain.ChannelAdminRights{PinMessages: true, ManageTopics: true, ChangeInfo: true},
	}); err != nil {
		t.Fatalf("promote bot: %v", err)
	}
	title := "Announcements"
	topic, err := fixture.router.BotAPIEditForumTopic(fixture.ctx, fixture.bot.ID, botAPIChannelIDForTest(fixture.channel.ID), domain.ForumGeneralTopicID, &title, nil)
	if err != nil {
		t.Fatalf("edit general topic: %v", err)
	}
	if topic.Title != title {
		t.Fatalf("edit response title = %q", topic.Title)
	}
	read, err := fixture.channels.GeneralForumTopic(fixture.ctx, fixture.bot.ID, fixture.channel.ID)
	if err != nil {
		t.Fatalf("general topic read: %v", err)
	}
	if read.Title != title {
		t.Fatalf("general topic read title = %q, want %q", read.Title, title)
	}
}

func TestBotAPIBanUnbanHonourParameters(t *testing.T) {
	fixture := newBotAPIFixFixture(t, true)
	other, err := fixture.userStore.Create(fixture.ctx, domain.User{AccessHash: 3001, Phone: "15550009201", FirstName: "Other"})
	if err != nil {
		t.Fatalf("create other: %v", err)
	}
	if _, err := fixture.channels.JoinChannel(fixture.ctx, other.ID, fixture.channel.ID, 11); err != nil {
		t.Fatalf("join: %v", err)
	}
	if _, err := fixture.channels.EditAdmin(fixture.ctx, fixture.owner.ID, domain.EditChannelAdminRequest{
		UserID: fixture.owner.ID, ChannelID: fixture.channel.ID, MemberID: fixture.bot.ID,
		AdminRights: domain.ChannelAdminRights{BanUsers: true, DeleteMessages: true},
	}); err != nil {
		t.Fatalf("promote bot: %v", err)
	}
	chatID := botAPIChannelIDForTest(fixture.channel.ID)
	// Restrict (not ban) the member. only_if_banned=true must leave the restriction alone.
	if _, err := fixture.channels.EditBanned(fixture.ctx, fixture.owner.ID, domain.EditChannelBannedRequest{
		UserID: fixture.owner.ID, ChannelID: fixture.channel.ID,
		Participant:  domain.Peer{Type: domain.PeerTypeUser, ID: other.ID},
		BannedRights: domain.ChannelBannedRights{SendPolls: true}, Date: 12,
	}); err != nil {
		t.Fatalf("restrict: %v", err)
	}
	if err := fixture.router.BotAPIUnbanChatMember(fixture.ctx, fixture.bot.ID, chatID, other.ID, true); err != nil {
		t.Fatalf("unban only_if_banned: %v", err)
	}
	member, err := fixture.channels.GetParticipant(fixture.ctx, fixture.bot.ID, fixture.channel.ID, other.ID)
	if err != nil {
		t.Fatalf("get participant: %v", err)
	}
	if !member.BannedRights.SendPolls {
		t.Fatalf("restriction was cleared by only_if_banned=true: %+v", member.BannedRights)
	}
	// Send a message from the member, then ban with revoke_messages=true.
	sent, err := fixture.channels.SendMessage(fixture.ctx, other.ID, domain.SendChannelMessageRequest{
		UserID: other.ID, ChannelID: fixture.channel.ID, RandomID: 77701, Message: "to delete", Date: 13,
	})
	if err != nil {
		t.Fatalf("send member message: %v", err)
	}
	fixture.sessions.AddUserChannelMembership(other.ID, fixture.channel.ID)
	if err := fixture.router.BotAPIBanChatMember(fixture.ctx, fixture.bot.ID, chatID, other.ID, 0, true); err != nil {
		t.Fatalf("ban with revoke: %v", err)
	}
	history, err := fixture.channels.GetMessages(fixture.ctx, fixture.owner.ID, fixture.channel.ID, []int{sent.Message.ID})
	if err == nil {
		for _, msg := range history.Messages {
			if msg.ID == sent.Message.ID && !msg.Deleted {
				t.Fatalf("revoke_messages left the banned member's message behind: %+v", msg)
			}
		}
	}
	online := fixture.sessions.onlineChannelMemberIDs(fixture.channel.ID)
	for _, uid := range online {
		if uid == other.ID {
			t.Fatalf("online membership index still contains banned user %d", other.ID)
		}
	}
	if err := fixture.router.BotAPIUnbanChatMember(fixture.ctx, fixture.bot.ID, chatID, other.ID, true); err != nil {
		t.Fatalf("unban banned: %v", err)
	}
	member, err = fixture.channels.GetParticipant(fixture.ctx, fixture.bot.ID, fixture.channel.ID, other.ID)
	if err != nil {
		return // removed from participant list is also an unban
	}
	if member.Status == domain.ChannelMemberBanned || member.Status == domain.ChannelMemberKicked {
		t.Fatalf("still banned after unban: %+v", member)
	}
}

func TestBotAPIBanRevokeRequiresBanRightBeforeDeleting(t *testing.T) {
	fixture := newBotAPIFixFixture(t, true)
	other, err := fixture.userStore.Create(fixture.ctx, domain.User{AccessHash: 3002, Phone: "15550009301", FirstName: "Other"})
	if err != nil {
		t.Fatalf("create other: %v", err)
	}
	if _, err := fixture.channels.JoinChannel(fixture.ctx, other.ID, fixture.channel.ID, 11); err != nil {
		t.Fatalf("join: %v", err)
	}
	// Bot may delete messages but may NOT ban.
	if _, err := fixture.channels.EditAdmin(fixture.ctx, fixture.owner.ID, domain.EditChannelAdminRequest{
		UserID: fixture.owner.ID, ChannelID: fixture.channel.ID, MemberID: fixture.bot.ID,
		AdminRights: domain.ChannelAdminRights{DeleteMessages: true},
	}); err != nil {
		t.Fatalf("promote bot: %v", err)
	}
	sent, err := fixture.channels.SendMessage(fixture.ctx, other.ID, domain.SendChannelMessageRequest{
		UserID: other.ID, ChannelID: fixture.channel.ID, RandomID: 77801, Message: "keep me", Date: 14,
	})
	if err != nil {
		t.Fatalf("send member message: %v", err)
	}
	err = fixture.router.BotAPIBanChatMember(fixture.ctx, fixture.bot.ID, botAPIChannelIDForTest(fixture.channel.ID), other.ID, 0, true)
	if err == nil || !strings.Contains(err.Error(), "CHAT_ADMIN_REQUIRED") {
		t.Fatalf("ban without BanUsers err = %v, want CHAT_ADMIN_REQUIRED", err)
	}
	history, err := fixture.channels.GetMessages(fixture.ctx, fixture.owner.ID, fixture.channel.ID, []int{sent.Message.ID})
	if err != nil {
		t.Fatalf("get messages: %v", err)
	}
	found := false
	for _, msg := range history.Messages {
		if msg.ID == sent.Message.ID && !msg.Deleted {
			found = true
		}
	}
	if !found {
		t.Fatal("revoke_messages deleted messages before the ban was authorized")
	}
}

func TestBotAPIBanRevokeRejectsCreatorBeforeDeleting(t *testing.T) {
	fixture := newBotAPIFixFixture(t, true)
	if _, err := fixture.channels.EditAdmin(fixture.ctx, fixture.owner.ID, domain.EditChannelAdminRequest{
		UserID: fixture.owner.ID, ChannelID: fixture.channel.ID, MemberID: fixture.bot.ID,
		AdminRights: domain.ChannelAdminRights{BanUsers: true, DeleteMessages: true},
	}); err != nil {
		t.Fatalf("promote bot: %v", err)
	}
	ownerMsg, err := fixture.channels.SendMessage(fixture.ctx, fixture.owner.ID, domain.SendChannelMessageRequest{
		UserID: fixture.owner.ID, ChannelID: fixture.channel.ID, RandomID: 77802, Message: "owner message", Date: 15,
	})
	if err != nil {
		t.Fatalf("send owner message: %v", err)
	}
	err = fixture.router.BotAPIBanChatMember(fixture.ctx, fixture.bot.ID, botAPIChannelIDForTest(fixture.channel.ID), fixture.owner.ID, 0, true)
	if err == nil || err.Error() != "USER_ID_INVALID" {
		t.Fatalf("ban creator err = %v, want USER_ID_INVALID", err)
	}
	history, err := fixture.channels.GetMessages(fixture.ctx, fixture.owner.ID, fixture.channel.ID, []int{ownerMsg.Message.ID})
	if err != nil {
		t.Fatalf("get messages: %v", err)
	}
	for _, msg := range history.Messages {
		if msg.ID == ownerMsg.Message.ID && msg.Deleted {
			t.Fatal("revoke_messages deleted the creator's message before the ban was rejected")
		}
	}
}

func TestBotAPIErrorMarkersFromSharedChannelHelpers(t *testing.T) {
	fixture := newBotAPIFixFixture(t, true)
	chatID := botAPIChannelIDForTest(fixture.channel.ID)
	badChatID := botAPIChannelIDForTest(999999)
	if err := fixture.router.BotAPISetChatTitle(fixture.ctx, fixture.bot.ID, badChatID, "x"); err == nil || err.Error() != "CHAT_ID_INVALID" {
		t.Fatalf("setChatTitle on invalid channel = %v, want CHAT_ID_INVALID", err)
	}
	if err := fixture.router.BotAPILeaveChat(fixture.ctx, fixture.bot.ID, badChatID); err == nil || err.Error() != "CHAT_ID_INVALID" {
		t.Fatalf("leaveChat on invalid channel = %v, want CHAT_ID_INVALID", err)
	}
	if _, err := fixture.channels.EditAdmin(fixture.ctx, fixture.owner.ID, domain.EditChannelAdminRequest{
		UserID: fixture.owner.ID, ChannelID: fixture.channel.ID, MemberID: fixture.bot.ID,
		AdminRights: domain.ChannelAdminRights{AddAdmins: true},
	}); err != nil {
		t.Fatalf("promote bot: %v", err)
	}
	if err := fixture.router.BotAPIPromoteChatMember(fixture.ctx, fixture.bot.ID, chatID, fixture.owner.ID, domain.ChannelAdminRights{}); err == nil || err.Error() != "USER_ID_INVALID" {
		t.Fatalf("promote creator err = %v, want USER_ID_INVALID", err)
	}
	// Non-forum channel: deleting a topic is a missing-forum/thread error, not BAD_REQUEST.
	if err := fixture.router.BotAPIDeleteForumTopic(fixture.ctx, fixture.bot.ID, chatID, 5); err == nil || err.Error() != "MESSAGE_THREAD_ID_INVALID" {
		t.Fatalf("deleteForumTopic on non-forum = %v, want MESSAGE_THREAD_ID_INVALID", err)
	}
	if _, err := fixture.channels.SetForum(fixture.ctx, fixture.owner.ID, fixture.channel.ID, true, false); err != nil {
		t.Fatalf("set forum: %v", err)
	}
	if err := fixture.router.BotAPIDeleteForumTopic(fixture.ctx, fixture.bot.ID, chatID, 999); err == nil || err.Error() != "MESSAGE_ID_INVALID" {
		t.Fatalf("deleteForumTopic unknown topic = %v, want MESSAGE_ID_INVALID", err)
	}
}

func TestBotAPIEditMessageMediaRejectsForeignMessageBeforeFetch(t *testing.T) {
	fixture := newBotAPIFixFixture(t, false)
	sent, err := fixture.messages.SendPrivateText(fixture.ctx, fixture.owner.ID, domain.SendPrivateTextRequest{
		SenderUserID: fixture.owner.ID, RecipientUserID: fixture.bot.ID, RandomID: 77901, Message: "from user", Date: 16,
	})
	if err != nil {
		t.Fatalf("user message: %v", err)
	}
	// The bot's copy of the user's message is not outgoing; editing media must
	// fail before any URL fetch.
	_, err = fixture.router.BotAPIEditMessageMedia(fixture.ctx, fixture.bot.ID, fixture.owner.ID, sent.RecipientMessage.ID, "document", domain.BotAPIFileInput{RemoteURL: "https://example.com/x.pdf"}, "", nil, false, nil)
	if err == nil || err.Error() != "MESSAGE_AUTHOR_REQUIRED" {
		t.Fatalf("edit media on foreign message = %v, want MESSAGE_AUTHOR_REQUIRED", err)
	}
}

// fakeLinkRefundBots implements just the BotsService/ledger methods the refund
// path touches, embedded via the interface so other methods stay unimplemented.
type fakeLinkRefundBots struct {
	BotsService
	link      domain.BotInvoiceLink
	refunded  bool
	refundID  string
	createErr error
	created   bool
}

type fakeStarsDeps struct{ StarsService }

func (f *fakeLinkRefundBots) BotInvoiceByCharge(context.Context, string) (domain.BotInvoice, bool, error) {
	return domain.BotInvoice{}, false, nil
}
func (f *fakeLinkRefundBots) BotInvoiceLinkByCharge(context.Context, string) (domain.BotInvoiceLink, bool, error) {
	return f.link, true, nil
}
func (f *fakeLinkRefundBots) PayBotInvoiceLink(context.Context, int64, int64, int) (domain.SendPrivateTextResult, error) {
	return domain.SendPrivateTextResult{}, nil
}
func (f *fakeLinkRefundBots) RefundBotInvoiceLink(_ context.Context, _, _ int64, chargeID string, _ int) error {
	f.refunded, f.refundID = true, chargeID
	return nil
}
func (f *fakeLinkRefundBots) CreateBotInvoiceLink(context.Context, int64, string, string, string, int64) (domain.BotInvoiceLink, error) {
	if f.createErr != nil {
		return domain.BotInvoiceLink{}, f.createErr
	}
	f.created = true
	return domain.BotInvoiceLink{ID: 1, Slug: "slug", BotUserID: 1001, Amount: 10, Currency: domain.PremiumCurrencyStars}, nil
}

func TestBotAPIRefundStarPaymentResolvesLinkInvoices(t *testing.T) {
	bots := &fakeLinkRefundBots{link: domain.BotInvoiceLink{ID: 5, BotUserID: 1001, PayerID: 7, Paid: true, ChargeID: "botinvlink-5", Amount: 10}}
	r := New(Config{}, Deps{Bots: bots, Stars: &fakeStarsDeps{}}, zaptest.NewLogger(t), clock.System)
	ok, err := r.BotAPIRefundStarPayment(context.Background(), 1001, 7, "botinvlink-5")
	if err != nil || !ok || !bots.refunded || bots.refundID != "botinvlink-5" {
		t.Fatalf("refund link = ok=%v err=%v refunded=%v id=%q", ok, err, bots.refunded, bots.refundID)
	}
	if _, err := r.BotAPIRefundStarPayment(context.Background(), 1001, 8, "botinvlink-5"); err == nil || err.Error() != "USER_ID_INVALID" {
		t.Fatalf("wrong payer err = %v, want USER_ID_INVALID", err)
	}
}

func TestBotAPICreateInvoiceLinkValidatesFields(t *testing.T) {
	bots := &fakeLinkRefundBots{}
	r := New(Config{}, Deps{Bots: bots}, zaptest.NewLogger(t), clock.System)
	longTitle := strings.Repeat("a", domain.BotInvoiceMaxTitle+1)
	if _, err := r.BotAPICreateInvoiceLink(context.Background(), 1001, longTitle, "", "", 10); err == nil || err.Error() != "TITLE_INVALID" {
		t.Fatalf("long title err = %v, want TITLE_INVALID", err)
	}
	longDesc := strings.Repeat("a", domain.BotInvoiceMaxDescription+1)
	if _, err := r.BotAPICreateInvoiceLink(context.Background(), 1001, "T", longDesc, "", 10); err == nil || err.Error() != "DESCRIPTION_INVALID" {
		t.Fatalf("long description err = %v, want DESCRIPTION_INVALID", err)
	}
	longPayload := strings.Repeat("a", domain.BotInvoiceMaxPayload+1)
	if _, err := r.BotAPICreateInvoiceLink(context.Background(), 1001, "T", "", longPayload, 10); err == nil || err.Error() != "PAYLOAD_INVALID" {
		t.Fatalf("long payload err = %v, want PAYLOAD_INVALID", err)
	}
	url, err := r.BotAPICreateInvoiceLink(context.Background(), 1001, "T", "", "p", 10)
	if err != nil || !strings.HasSuffix(url, "/$slug") || !bots.created {
		t.Fatalf("create link = %q err=%v created=%v", url, err, bots.created)
	}
}
