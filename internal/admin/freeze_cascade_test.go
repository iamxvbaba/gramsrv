package admin

import (
	"context"
	"strings"
	"testing"
	"time"

	"telesrv/internal/domain"
)

type fakeBotOwnerLister struct {
	bots []domain.BotProfile
	err  error
}

func (f fakeBotOwnerLister) ListBotsByOwner(context.Context, int64) ([]domain.BotProfile, error) {
	return f.bots, f.err
}

func TestCascadeFreezeToOwnedBots(t *testing.T) {
	restrictions := &fakeRestrictionStore{}
	svc := NewService(Dependencies{
		Restrictions: restrictions,
		BotsOwned: fakeBotOwnerLister{bots: []domain.BotProfile{
			{BotUserID: 500, OwnerUserID: 100},
			{BotUserID: 501, OwnerUserID: 100},
			{BotUserID: 100, OwnerUserID: 100}, // the owner row itself must be skipped
		}},
	})
	now := time.Unix(1_700_000_000, 0).UTC()
	req := SetAccountFrozenRequest{UserID: 100, Frozen: true, Until: now.Add(24 * time.Hour)}
	req.Reason = "abuse"
	req.Actor = "op"

	if n, err := svc.cascadeFreezeToOwnedBots(context.Background(), req, now); err != nil || n != 2 {
		t.Fatalf("cascaded = %d err = %v, want 2/nil", n, err)
	}
	for _, id := range []int64{500, 501} {
		freeze, ok := restrictions.items[id]
		if !ok || !freeze.Frozen || !strings.HasPrefix(freeze.Reason, "owner frozen: 100:") {
			t.Fatalf("bot %d freeze = %+v", id, freeze)
		}
	}

	req.Frozen = false
	req.Until = time.Time{}
	if n, err := svc.cascadeFreezeToOwnedBots(context.Background(), req, now.Add(time.Hour)); err != nil || n != 2 {
		t.Fatalf("unfreeze cascaded = %d err = %v, want 2/nil", n, err)
	}
	for _, id := range []int64{500, 501} {
		if freeze := restrictions.items[id]; freeze.Frozen {
			t.Fatalf("bot %d still frozen after unfreeze", id)
		}
	}
}

func TestCascadeFreezeDoesNotLiftDirectBotFreeze(t *testing.T) {
	restrictions := &fakeRestrictionStore{items: map[int64]domain.AccountFreeze{
		500: {UserID: 500, Frozen: true, Reason: "operator ban"},
	}}
	svc := NewService(Dependencies{
		Restrictions: restrictions,
		BotsOwned:    fakeBotOwnerLister{bots: []domain.BotProfile{{BotUserID: 500, OwnerUserID: 100}}},
	})
	req := SetAccountFrozenRequest{UserID: 100, Frozen: false}
	if n, err := svc.cascadeFreezeToOwnedBots(context.Background(), req, time.Unix(1_700_000_000, 0).UTC()); err != nil || n != 0 {
		t.Fatalf("cascaded = %d err = %v, want 0/nil", n, err)
	}
	if freeze := restrictions.items[500]; !freeze.Frozen {
		t.Fatal("a directly-frozen bot must not be lifted by owner unfreeze")
	}
}
