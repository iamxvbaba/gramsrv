package rpc

import (
	"context"
	"testing"

	"telesrv/internal/domain"
)

// botAPIContactsStub implements the one contacts predicate the Bot API send
// precheck uses. The embedded interface keeps the other methods unreachable.
type botAPIContactsStub struct {
	ContactsService
	blocked map[[2]int64]bool
}

func (s *botAPIContactsStub) IsBlocked(_ context.Context, userID, peerUserID int64) (bool, error) {
	return s.blocked[[2]int64{userID, peerUserID}], nil
}

type botAPIEmptyPremium struct {
	PremiumService
}

func TestBotAPIPrivateSendsRejectBlockingRecipient(t *testing.T) {
	fixture := newBotAPIFixFixture(t, false)
	contacts := &botAPIContactsStub{blocked: map[[2]int64]bool{
		{fixture.owner.ID, fixture.bot.ID}: true,
	}}
	fixture.router.deps.Contacts = contacts
	fixture.router.deps.Premium = &botAPIEmptyPremium{}

	ctx := fixture.ctx
	botID, ownerID := fixture.bot.ID, fixture.owner.ID
	replyMarkup := &domain.MessageReplyMarkup{Type: domain.MessageReplyMarkupInline, Inline: [][]domain.MarkupButton{{{Type: domain.MarkupButtonCallback, Text: "ok", Data: []byte("ok")}}}}
	check := func(name string, err error) {
		t.Helper()
		if err == nil || err.Error() != "CHAT_FORBIDDEN" {
			t.Errorf("%s err = %v, want CHAT_FORBIDDEN", name, err)
		}
	}

	_, err := fixture.router.BotAPISendMessage(ctx, botID, ownerID, "hello", nil, nil, false, false, 0)
	check("sendMessage", err)

	_, err = fixture.router.BotAPISendRichMessage(ctx, botID, ownerID, domain.BotAPIRichMessageInput{HTML: "<p>hello</p>"}, replyMarkup, false, false, 0, 0)
	check("sendRichMessage", err)

	_, err = fixture.router.BotAPISendMedia(ctx, botID, ownerID, "document", "", "", "a.txt", "text/plain", []byte("x"), "", nil, nil, false, 0)
	check("sendMedia", err)

	items := []domain.BotAPIMediaGroupItem{
		{Kind: "document", File: domain.BotAPIFileInput{FileName: "a.txt", Bytes: []byte("a")}},
		{Kind: "document", File: domain.BotAPIFileInput{FileName: "b.txt", Bytes: []byte("b")}},
	}
	_, err = fixture.router.BotAPISendMediaGroup(ctx, botID, ownerID, items, false, false, 0, 0)
	check("sendMediaGroup", err)

	_, err = fixture.router.BotAPISendDice(ctx, botID, ownerID, "", false, false, 0, 0)
	check("sendDice", err)

	_, err = fixture.router.BotAPISendPoll(ctx, botID, ownerID, domain.BotAPIPollInput{
		Question: "Q", Answers: []domain.BotAPIPollAnswer{{Text: "A"}, {Text: "B"}}, Anonymous: true,
	}, false, false, 0, 0)
	check("sendPoll", err)

	_, err = fixture.router.BotAPIForwardMessages(ctx, botID, ownerID, botID, []int{1}, false, false, 0, 0)
	check("forwardMessages", err)

	_, err = fixture.router.BotAPICopyMessages(ctx, botID, ownerID, botID, []int{1}, "", false, nil, false, false, 0, 0, nil)
	check("copyMessages", err)

	ok, err := fixture.router.BotAPIGiftPremiumSubscription(ctx, botID, ownerID, 1, 1, domain.PremiumGiftMessage{}, "req")
	check("giftPremiumSubscription", err)
	if ok {
		t.Error("giftPremiumSubscription = true, want false")
	}

	_, err = fixture.router.BotAPISendInvoice(ctx, botID, ownerID, "Title", "Description", "payload", 1)
	check("sendInvoice", err)
}
