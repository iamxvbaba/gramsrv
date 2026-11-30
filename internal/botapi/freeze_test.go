package botapi

import (
	"context"
	"errors"
	"testing"

	"telesrv/internal/domain"
)

type fakeBotAPIFreezes struct {
	frozen map[int64]bool
	err    error
}

func (f fakeBotAPIFreezes) AccountFreeze(_ context.Context, userID int64) (domain.AccountFreeze, bool, error) {
	if f.err != nil {
		return domain.AccountFreeze{}, false, f.err
	}
	return domain.AccountFreeze{UserID: userID, Frozen: f.frozen[userID]}, true, nil
}

func TestBotBannedFreezeCheck(t *testing.T) {
	ctx := context.Background()
	bots := &fakeBotAPIBots{profile: domain.BotProfile{BotUserID: 5, OwnerUserID: 9}}

	frozenOwner := &handler{bots: bots, freezes: fakeBotAPIFreezes{frozen: map[int64]bool{9: true}}}
	if banned, err := frozenOwner.botBanned(ctx, 5); err != nil || !banned {
		t.Fatalf("frozen owner: banned=%v err=%v, want true/nil", banned, err)
	}

	frozenBot := &handler{bots: bots, freezes: fakeBotAPIFreezes{frozen: map[int64]bool{5: true}}}
	if banned, err := frozenBot.botBanned(ctx, 5); err != nil || !banned {
		t.Fatalf("frozen bot: banned=%v err=%v, want true/nil", banned, err)
	}

	clean := &handler{bots: bots, freezes: fakeBotAPIFreezes{frozen: map[int64]bool{}}}
	if banned, err := clean.botBanned(ctx, 5); err != nil || banned {
		t.Fatalf("clean: banned=%v err=%v, want false/nil", banned, err)
	}

	failing := &handler{bots: bots, freezes: fakeBotAPIFreezes{err: errors.New("store down")}}
	if _, err := failing.botBanned(ctx, 5); err == nil {
		t.Fatal("lookup failure must surface as an error (500), not a silent ban")
	}

	unconfigured := &handler{bots: bots}
	if banned, err := unconfigured.botBanned(ctx, 5); err != nil || banned {
		t.Fatalf("unconfigured: banned=%v err=%v, want false/nil", banned, err)
	}
}

func TestAPIErrorDescriptionContentBlocked(t *testing.T) {
	if got := apiErrorDescription(errors.New("MESSAGE_CONTENT_BLOCKED")); got != "MESSAGE_CONTENT_BLOCKED" {
		t.Fatalf("description = %q, want MESSAGE_CONTENT_BLOCKED", got)
	}
}
