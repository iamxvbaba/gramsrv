package rpc

import (
	"context"
	"strings"
	"testing"

	"github.com/iamxvbaba/td/tg"

	"telesrv/internal/domain"
)

func TestBotAPIEditInlineMessageMedia(t *testing.T) {
	ctx := context.Background()
	f := newInlineBotRPCTestFixture(t)
	sessions := &captureSessions{}
	f.router.deps.Sessions = sessions
	ownerCtx := WithUserID(ctx, f.owner.ID)
	botCtx := WithUserID(ctx, f.bot.ID)

	queryID, _ := f.router.inlines.registerWithCacheKey(f.router.clock.Now(), f.bot.ID, f.owner.ID, domain.Peer{Type: domain.PeerTypeUser, ID: f.peer.ID}, inlineCacheKey{query: "inline-media"})
	mediaResult := inlineDocumentResult("media-1", f.document, "before media")
	mediaAuto := mediaResult.(*tg.InputBotInlineResultDocument).SendMessage.(*tg.InputBotInlineMessageMediaAuto)
	mediaAuto.SetReplyMarkup(&tg.ReplyInlineMarkup{Rows: []tg.KeyboardInlineButtonRow{{
		Buttons: []tg.KeyboardInlineButton{{Text: "Open", Type: &tg.InlineButtonTypeCallback{Data: []byte("v1")}}},
	}}})
	if ok, err := f.router.onMessagesSetInlineBotResults(botCtx, &tg.MessagesSetInlineBotResultsRequest{
		QueryID: queryID,
		Results: []tg.InputBotInlineResultClass{mediaResult},
	}); err != nil || !ok {
		t.Fatalf("set inline results = %v,%v, want true,nil", ok, err)
	}
	if _, err := f.router.onMessagesSendInlineBotResult(ownerCtx, &tg.MessagesSendInlineBotResultRequest{
		Peer:     inputPeerUser(f.peer),
		RandomID: 991901,
		QueryID:  queryID,
		ID:       "media-1",
	}); err != nil {
		t.Fatalf("send inline bot result: %v", err)
	}
	feedback := inlineSendFeedbackFromSessions(t, sessions, f.bot.ID)
	rawID, ok := feedback.GetMsgID()
	if !ok {
		t.Fatal("inline send feedback missing msg_id")
	}
	msgID64, ok := rawID.(*tg.InputBotInlineMessageID64)
	if !ok {
		t.Fatalf("inline msg_id = %T, want id64", rawID)
	}
	inlineID := *domainInlineMessageID(msgID64)
	ok, err := f.router.BotAPIEditInlineMessageMedia(ctx, f.bot.ID, inlineID, "document", domain.BotAPIFileInput{RemoteURL: "https://example.com/new.pdf"}, "after media", nil, false, nil)
	if err != nil || !ok {
		t.Fatalf("BotAPIEditInlineMessageMedia = %v,%v, want true,nil", ok, err)
	}
	history, err := f.router.deps.Messages.GetHistory(ctx, f.owner.ID, domain.MessageFilter{
		HasPeer: true,
		Peer:    domain.Peer{Type: domain.PeerTypeUser, ID: f.peer.ID},
		Limit:   1,
	})
	if err != nil || len(history.Messages) != 1 {
		t.Fatalf("owner history len = %d err=%v, want 1,nil", len(history.Messages), err)
	}
	msg := history.Messages[0]
	if msg.Body != "after media" || msg.ViaBotID != f.bot.ID {
		t.Fatalf("edited inline message = %+v, want updated caption via bot", msg)
	}
	if msg.Media == nil || msg.Media.Kind != domain.MessageMediaKindDocument || msg.Media.Document == nil || msg.Media.Document.ID == f.document.ID {
		t.Fatalf("edited inline media = %+v, want replacement document", msg.Media)
	}
	badID := inlineID
	badID.AccessHash++
	if _, err := f.router.BotAPIEditInlineMessageMedia(ctx, f.bot.ID, badID, "document", domain.BotAPIFileInput{RemoteURL: "https://example.com/new.pdf"}, "", nil, false, nil); err == nil || !strings.Contains(err.Error(), "MESSAGE_ID_INVALID") {
		t.Fatalf("bad inline media edit err = %v, want MESSAGE_ID_INVALID", err)
	}
}

func TestBotAPIEditInlineMessageLiveLocationAndStop(t *testing.T) {
	ctx := context.Background()
	f := newBotAPIFixFixture(t, false)
	now := int(f.router.clock.Now().Unix())
	sent, err := f.messages.SendPrivateText(ctx, f.bot.ID, domain.SendPrivateTextRequest{
		SenderUserID:    f.bot.ID,
		RecipientUserID: f.owner.ID,
		RandomID:        991902,
		Message:         "live inline",
		Date:            now - 5,
		ViaBotID:        f.bot.ID,
		Media: &domain.MessageMedia{
			Kind:    domain.MessageMediaKindGeoLive,
			GeoLive: &domain.MessageGeoLive{Geo: domain.MessageGeoPoint{Lat: 1, Long: 2}, Period: 900},
		},
	})
	if err != nil {
		t.Fatalf("send live location: %v", err)
	}
	rawID := f.router.inputInlineMessageIDForPrivateMessage(f.bot.ID, sent.SenderMessage)
	msgID64, ok := rawID.(*tg.InputBotInlineMessageID64)
	if !ok {
		t.Fatalf("inline msg_id = %T, want id64", rawID)
	}
	inlineID := *domainInlineMessageID(msgID64)
	ok, err = f.router.BotAPIEditInlineMessageLiveLocation(ctx, f.bot.ID, inlineID, 40.5, -3.25, 10, 90, 120, false, nil)
	if err != nil || !ok {
		t.Fatalf("BotAPIEditInlineMessageLiveLocation = %v,%v, want true,nil", ok, err)
	}
	history, err := f.messages.GetHistory(ctx, f.bot.ID, domain.MessageFilter{
		HasPeer: true,
		Peer:    domain.Peer{Type: domain.PeerTypeUser, ID: f.owner.ID},
		Limit:   1,
	})
	if err != nil || len(history.Messages) != 1 || history.Messages[0].Media == nil || history.Messages[0].Media.GeoLive == nil {
		t.Fatalf("bot history after live edit = %+v err=%v", history.Messages, err)
	}
	live := history.Messages[0].Media.GeoLive
	if live.Geo.Lat != 40.5 || live.Geo.Long != -3.25 || live.Geo.AccuracyRadius != 10 || live.Heading != 90 || live.ProximityNotificationRadius != 120 || live.Period != 900 {
		t.Fatalf("edited live = %+v, want new coordinates preserving period", live)
	}
	ok, err = f.router.BotAPIStopInlineMessageLiveLocation(ctx, f.bot.ID, inlineID, false, nil)
	if err != nil || !ok {
		t.Fatalf("BotAPIStopInlineMessageLiveLocation = %v,%v, want true,nil", ok, err)
	}
	history, err = f.messages.GetHistory(ctx, f.bot.ID, domain.MessageFilter{
		HasPeer: true,
		Peer:    domain.Peer{Type: domain.PeerTypeUser, ID: f.owner.ID},
		Limit:   1,
	})
	if err != nil || len(history.Messages) != 1 || history.Messages[0].Media == nil || history.Messages[0].Media.GeoLive == nil {
		t.Fatalf("bot history after stop = %+v err=%v", history.Messages, err)
	}
	if period := history.Messages[0].Media.GeoLive.Period; period < 1 || period >= 900 {
		t.Fatalf("stopped live period = %d, want collapsed < 900", period)
	}
}
