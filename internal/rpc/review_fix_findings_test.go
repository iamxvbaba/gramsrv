package rpc

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tgerr"
	"go.uber.org/zap/zaptest"

	"telesrv/internal/domain"
	"telesrv/internal/store"
	"telesrv/internal/store/memory"
)

type blockFromRepliesMessages struct {
	MessagesService
	msgs []domain.Message
}

func (f *blockFromRepliesMessages) GetMessages(context.Context, int64, []int) (domain.MessageList, error) {
	return domain.MessageList{Messages: append([]domain.Message(nil), f.msgs...)}, nil
}

func (f *blockFromRepliesMessages) DeleteHistory(context.Context, int64, domain.DeleteHistoryRequest) (domain.DeleteMessagesResult, error) {
	return domain.DeleteMessagesResult{}, nil
}

func (f *blockFromRepliesMessages) DeleteMessages(context.Context, int64, domain.DeleteMessagesRequest) (domain.DeleteMessagesResult, error) {
	return domain.DeleteMessagesResult{}, nil
}

type blockFromRepliesStories struct {
	StoriesService
}

func (f *blockFromRepliesStories) ListOwnerActiveStories(context.Context, int64, domain.Peer, int, int) (domain.StoryList, error) {
	return domain.StoryList{}, nil
}

type blockFromRepliesContacts struct {
	ContactsService
	calls int
	err   error
}

func (f *blockFromRepliesContacts) MutateBlocklist(context.Context, store.BlocklistMutation, store.DeliveryEffectsBuilder[store.BlocklistMutationSnapshot]) (store.BlocklistMutationSnapshot, error) {
	f.calls++
	return store.BlocklistMutationSnapshot{}, f.err
}

type blockFromRepliesModeration struct {
	ModerationService
	calls int
}

func (f *blockFromRepliesModeration) ReportPeer(context.Context, int64, domain.ModerationReportSource, domain.Peer, domain.ModerationReason, string, string, time.Time) (domain.ModerationReport, bool, error) {
	f.calls++
	return domain.ModerationReport{}, true, nil
}

func TestContactsBlockFromRepliesOwnMessageAndBlocklistFailureLeaveNoSideEffects(t *testing.T) {
	ctx := context.Background()
	const ownerID = int64(101)
	const otherID = int64(102)

	moderation := &blockFromRepliesModeration{}
	peerSpam := memory.NewPeerSpamStore()
	contacts := &blockFromRepliesContacts{err: store.ErrBlocklistInvalid}
	selfMessages := &blockFromRepliesMessages{msgs: []domain.Message{{
		ID: 1, From: domain.Peer{Type: domain.PeerTypeUser, ID: ownerID},
	}}}
	r := New(Config{}, Deps{
		Messages:   selfMessages,
		Contacts:   contacts,
		Stories:    &blockFromRepliesStories{},
		Moderation: moderation,
		PeerSpam:   peerSpam,
	}, zaptest.NewLogger(t), fixedClock{})
	userCtx := WithUserID(ctx, ownerID)
	if _, err := r.onContactsBlockFromReplies(userCtx, &tg.ContactsBlockFromRepliesRequest{MsgID: 1, ReportSpam: true}); err != nil {
		t.Fatalf("own-message blockFromReplies: %v", err)
	}
	if contacts.calls != 0 || moderation.calls != 0 {
		t.Fatalf("own message side effects contacts=%d moderation=%d, want 0/0", contacts.calls, moderation.calls)
	}
	if marks, _ := peerSpam.PeerSpamFor(ctx, ownerID, []domain.Peer{{Type: domain.PeerTypeUser, ID: ownerID}}); len(marks) != 0 {
		t.Fatalf("own message marked spam: %v", marks)
	}

	otherMessages := &blockFromRepliesMessages{msgs: []domain.Message{{
		ID: 2, From: domain.Peer{Type: domain.PeerTypeUser, ID: otherID},
	}}}
	contacts = &blockFromRepliesContacts{err: store.ErrBlocklistInvalid}
	moderation = &blockFromRepliesModeration{}
	r = New(Config{}, Deps{
		Messages:   otherMessages,
		Contacts:   contacts,
		Stories:    &blockFromRepliesStories{},
		Moderation: moderation,
		PeerSpam:   peerSpam,
	}, zaptest.NewLogger(t), fixedClock{})
	if _, err := r.onContactsBlockFromReplies(userCtx, &tg.ContactsBlockFromRepliesRequest{MsgID: 2, ReportSpam: true}); err == nil {
		t.Fatal("blockFromReplies with failing blocklist succeeded")
	}
	if contacts.calls != 1 {
		t.Fatalf("blocklist calls = %d, want 1", contacts.calls)
	}
	if moderation.calls != 0 {
		t.Fatalf("moderation calls after failed blocklist = %d, want 0", moderation.calls)
	}
	if marks, _ := peerSpam.PeerSpamFor(ctx, ownerID, []domain.Peer{{Type: domain.PeerTypeUser, ID: otherID}}); len(marks) != 0 {
		t.Fatalf("failed blockFromReplies marked spam: %v", marks)
	}
}

func TestStatsGetStoryPublicForwardsReturnsOffsetInvalidForLongOffset(t *testing.T) {
	r := New(Config{}, Deps{}, zaptest.NewLogger(t), fixedClock{})
	_, err := r.onStatsGetStoryPublicForwards(context.Background(), &tg.StatsGetStoryPublicForwardsRequest{
		ID:     1,
		Limit:  1,
		Offset: strings.Repeat("x", maxStatsOffsetLength+1),
	})
	if err == nil || !tgerr.Is(err, "OFFSET_INVALID") {
		t.Fatalf("long offset err = %v, want OFFSET_INVALID", err)
	}
}

type noPerUserMenuButtonBots struct {
	BotsService
	globalCalls int
}

func (f *noPerUserMenuButtonBots) BotInfo(context.Context, int64) (domain.BotProfile, bool, error) {
	return domain.BotProfile{BotUserID: 555}, true, nil
}

func (f *noPerUserMenuButtonBots) GetBotMenuButton(context.Context, int64) (domain.BotMenuButton, error) {
	f.globalCalls++
	return domain.BotMenuButton{Type: domain.BotMenuButtonCommands}, nil
}

func TestBotsGetBotMenuButtonPerUserRequiresUserOverrideCapability(t *testing.T) {
	bots := &noPerUserMenuButtonBots{}
	r := New(Config{}, Deps{Bots: bots}, zaptest.NewLogger(t), fixedClock{})
	_, err := r.onBotsGetBotMenuButton(WithUserID(context.Background(), 555), &tg.InputUserSelf{})
	if err == nil || !tgerr.Is(err, "BUTTON_INVALID") {
		t.Fatalf("per-user menu without capability err = %v, want BUTTON_INVALID", err)
	}
	if bots.globalCalls != 0 {
		t.Fatalf("global menu fallback calls = %d, want 0", bots.globalCalls)
	}
	if !strings.Contains(err.Error(), "BUTTON_INVALID") {
		t.Fatalf("unexpected error text %q", err.Error())
	}
}
