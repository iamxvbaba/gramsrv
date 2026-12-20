package botapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"go.uber.org/zap"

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
	if banned, err := frozenOwner.botBanned(ctx, 5, "sendMessage"); err != nil || !banned {
		t.Fatalf("frozen owner: banned=%v err=%v, want true/nil", banned, err)
	}

	frozenBot := &handler{bots: bots, freezes: fakeBotAPIFreezes{frozen: map[int64]bool{5: true}}}
	if banned, err := frozenBot.botBanned(ctx, 5, "sendMessage"); err != nil || !banned {
		t.Fatalf("frozen bot: banned=%v err=%v, want true/nil", banned, err)
	}

	clean := &handler{bots: bots, freezes: fakeBotAPIFreezes{frozen: map[int64]bool{}}}
	if banned, err := clean.botBanned(ctx, 5, "sendMessage"); err != nil || banned {
		t.Fatalf("clean: banned=%v err=%v, want false/nil", banned, err)
	}

	failing := &handler{bots: bots, freezes: fakeBotAPIFreezes{err: errors.New("store down")}}
	if _, err := failing.botBanned(ctx, 5, "sendMessage"); err == nil {
		t.Fatal("lookup failure must surface as an error (500), not a silent ban")
	}

	unconfigured := &handler{bots: bots}
	if banned, err := unconfigured.botBanned(ctx, 5, "sendMessage"); err != nil || banned {
		t.Fatalf("unconfigured: banned=%v err=%v, want false/nil", banned, err)
	}
}

func TestBotBannedReadonlyPolicyAllowsReadsAndBlocksWrites(t *testing.T) {
	ctx := context.Background()
	bots := &fakeBotAPIBots{profile: domain.BotProfile{BotUserID: 5, OwnerUserID: 9}}
	h := &handler{
		bots:         bots,
		freezes:      fakeBotAPIFreezes{frozen: map[int64]bool{9: true}},
		freezePolicy: "readonly",
	}

	for _, method := range []string{"getMe", "getFile", "getUpdates", "getChat", "getMyStarBalance"} {
		if banned, err := h.botBanned(ctx, 5, method); err != nil || banned {
			t.Errorf("readonly read %q: banned=%v err=%v, want false/nil", method, banned, err)
		}
	}
	for _, method := range []string{"sendMessage", "sendMedia", "deleteWebhook", "setMyCommands", "futureWriteMethod"} {
		if banned, err := h.botBanned(ctx, 5, method); err != nil || !banned {
			t.Errorf("readonly write %q: banned=%v err=%v, want true/nil", method, banned, err)
		}
	}
}

func TestBotAPIReadonlyPolicyHTTPFreezeGate(t *testing.T) {
	profile := domain.BotProfile{BotUserID: 5, OwnerUserID: 9, TokenSecret: "secret"}
	bots := &fakeBotAPIBots{profile: profile}
	gateway := &fakeBotAPIGateway{}
	freezes := fakeBotAPIFreezes{frozen: map[int64]bool{5: true}}
	for _, policy := range []string{"ban", "readonly"} {
		h := &handler{bots: bots, gateway: gateway, freezes: freezes, freezePolicy: policy, logger: zap.NewNop()}
		handler := h.routes()

		write := performBotAPIRequest(t, handler, profile, "sendMessage", `{"chat_id":1,"text":"hello"}`)
		if write.Code != http.StatusUnauthorized || !strings.Contains(write.Body.String(), "BOT_BANNED") {
			t.Fatalf("policy %s write: status=%d body=%s, want 401 BOT_BANNED", policy, write.Code, write.Body.String())
		}
		if gateway.sendCalled {
			t.Fatalf("policy %s write reached gateway", policy)
		}

		read := performBotAPIRequest(t, handler, profile, "getMe", "")
		if policy == "readonly" {
			if read.Code != http.StatusOK {
				t.Fatalf("policy %s read: status=%d body=%s, want 200", policy, read.Code, read.Body.String())
			}
		} else if read.Code != http.StatusUnauthorized || !strings.Contains(read.Body.String(), "BOT_BANNED") {
			t.Fatalf("policy %s read: status=%d body=%s, want 401 BOT_BANNED", policy, read.Code, read.Body.String())
		}
	}
}

func TestAPIErrorDescriptionContentBlocked(t *testing.T) {
	if got := apiErrorDescription(errors.New("MESSAGE_CONTENT_BLOCKED")); got != "MESSAGE_CONTENT_BLOCKED" {
		t.Fatalf("description = %q, want MESSAGE_CONTENT_BLOCKED", got)
	}
}
