package memory

import (
	"context"
	"testing"

	"telesrv/internal/domain"
)

func TestChannelMemberEventCompactionPreservesLatestBaseline(t *testing.T) {
	ctx := context.Background()
	store := NewChannelStore()
	store.memberEvents[1] = []domain.ChannelMemberEvent{
		{ChannelID: 1, UserID: 10, Date: 100, Type: domain.ChannelMemberEventJoin},
		{ChannelID: 1, UserID: 10, Date: 200, Type: domain.ChannelMemberEventLeave},
		{ChannelID: 1, UserID: 10, Date: 300, Type: domain.ChannelMemberEventJoin},
		{ChannelID: 1, UserID: 20, Date: 150, Type: domain.ChannelMemberEventJoin},
		{ChannelID: 1, UserID: 20, Date: 600, Type: domain.ChannelMemberEventLeave},
	}
	deleted, err := store.CompactExpiredChannelMemberEvents(ctx, 500, 1)
	if err != nil || deleted != 1 {
		t.Fatalf("compact limit 1 = %d/%v, want 1", deleted, err)
	}
	deleted, err = store.CompactExpiredChannelMemberEvents(ctx, 500, 100)
	if err != nil || deleted != 1 {
		t.Fatalf("compact remaining = %d/%v, want 1", deleted, err)
	}
	events := store.memberEvents[1]
	if len(events) != 3 {
		t.Fatalf("remaining events = %+v, want one pre-cutoff baseline per user plus the post-cutoff event", events)
	}
	for _, event := range events {
		if event.UserID == 10 && (event.Date != 300 || event.Type != domain.ChannelMemberEventJoin) {
			t.Fatalf("user 10 preserved event = %+v, want join at 300", event)
		}
		if event.UserID == 20 && event.Date == 150 && event.Type != domain.ChannelMemberEventJoin {
			t.Fatalf("user 20 baseline event = %+v, want join at 150", event)
		}
		if event.UserID == 20 && event.Date == 600 && event.Type != domain.ChannelMemberEventLeave {
			t.Fatalf("user 20 post-cutoff event = %+v, want leave at 600", event)
		}
	}
	// The preserved baseline still reports user 10 active for a period after cutoff.
	period := domain.StatsPeriod{MinDate: 700, MaxDate: 800}
	days := []domain.ChannelStatsDay{{Date: 700}}
	replay := domain.ReplayChannelMembership(events, period, days)
	if replay.Previous != 1 {
		t.Fatalf("replay previous members = %d, want 1 baseline member", replay.Previous)
	}
}

func TestDeletedChannelEventsCompactionMemory(t *testing.T) {
	ctx := context.Background()
	channels := NewChannelStore()
	channels.channels[7] = domain.Channel{ID: 7, Deleted: true}
	channels.memberEvents[7] = []domain.ChannelMemberEvent{
		{ChannelID: 7, UserID: 10, Date: 600, Type: domain.ChannelMemberEventJoin},
	}
	notify := NewPasswordStore()
	channels.AttachNotifySettingsStore(notify)
	notify.notifyEvents[10] = []domain.NotifySettingEvent{
		{OwnerUserID: 10, Type: domain.NotifySettingEventUpdate, Date: 600,
			Scope: domain.NotifyScope{Kind: domain.NotifyScopePeer, Peer: domain.Peer{Type: domain.PeerTypeChannel, ID: 7}}},
		{OwnerUserID: 10, Type: domain.NotifySettingEventUpdate, Date: 600,
			Scope: domain.NotifyScope{Kind: domain.NotifyScopeBroadcasts}},
	}
	deleted, err := channels.CompactExpiredChannelMemberEvents(ctx, 500, 100)
	if err != nil || deleted != 1 {
		t.Fatalf("compact deleted channel member events = %d/%v, want 1", deleted, err)
	}
	if len(channels.memberEvents[7]) != 0 {
		t.Fatalf("deleted channel member events = %+v, want none", channels.memberEvents[7])
	}
	deleted, err = notify.CompactExpiredNotifySettingEvents(ctx, 500, 100)
	if err != nil || deleted != 1 {
		t.Fatalf("compact deleted channel notify events = %d/%v, want 1", deleted, err)
	}
	events := notify.notifyEvents[10]
	if len(events) != 1 || events[0].Scope.Kind != domain.NotifyScopeBroadcasts {
		t.Fatalf("remaining notify events = %+v, want only broadcast", events)
	}
}

func TestNotifySettingEventCompactionPreservesLatestScopeState(t *testing.T) {
	ctx := context.Background()
	store := NewPasswordStore()
	owner := int64(101)
	store.notifyEvents[owner] = []domain.NotifySettingEvent{
		{OwnerUserID: owner, Type: domain.NotifySettingEventUpdate, Date: 100, Scope: domain.NotifyScope{Kind: domain.NotifyScopeBroadcasts}},
		{OwnerUserID: owner, Type: domain.NotifySettingEventReset, Date: 150},
		{OwnerUserID: owner, Type: domain.NotifySettingEventUpdate, Date: 200, Scope: domain.NotifyScope{Kind: domain.NotifyScopeBroadcasts}},
		{OwnerUserID: owner, Type: domain.NotifySettingEventUpdate, Date: 220, Scope: domain.NotifyScope{Kind: domain.NotifyScopePeer, Peer: domain.Peer{Type: domain.PeerTypeChannel, ID: 7}}},
		{OwnerUserID: owner, Type: domain.NotifySettingEventUpdate, Date: 600, Scope: domain.NotifyScope{Kind: domain.NotifyScopeBroadcasts}},
	}
	deleted, err := store.CompactExpiredNotifySettingEvents(ctx, 500, 100)
	if err != nil || deleted != 1 {
		t.Fatalf("compact = %d/%v, want 1", deleted, err)
	}
	events := store.notifyEvents[owner]
	if len(events) != 4 {
		t.Fatalf("remaining notify events = %+v, want latest reset/update per scope plus post-cutoff event", events)
	}
	// Latest reset (150) and latest broadcast update (200) are preserved before
	// cutoff; older broadcast update at 100 is removed.
	var hasReset, hasBroadcast200, hasPostCutoff bool
	for _, event := range events {
		switch {
		case event.Type == domain.NotifySettingEventReset && event.Date == 150:
			hasReset = true
		case event.Type == domain.NotifySettingEventUpdate && event.Date == 200 && event.Scope.Kind == domain.NotifyScopeBroadcasts:
			hasBroadcast200 = true
		case event.Date == 600:
			hasPostCutoff = true
		}
	}
	if !hasReset || !hasBroadcast200 || !hasPostCutoff {
		t.Fatalf("remaining notify events = %+v, want reset@150 broadcast@200 cutoff@600", events)
	}
}
