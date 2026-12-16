package postgres

import (
	"context"
	"testing"

	"telesrv/internal/domain"
)

func TestStatsEventLedgerCompactionPostgres(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	suffix := randomSuffix(t)
	users := NewUserStore(pool)
	owner, err := users.Create(ctx, domain.User{AccessHash: 99851, Phone: "+1888" + suffix + "61", FirstName: "LedgerOwner"})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	member, err := users.Create(ctx, domain.User{AccessHash: 99852, Phone: "+1888" + suffix + "62", FirstName: "LedgerMember"})
	if err != nil {
		t.Fatalf("create member: %v", err)
	}
	channels := NewChannelStore(pool)
	created, err := channels.CreateChannel(ctx, domain.CreateChannelRequest{
		CreatorUserID: owner.ID, Title: "Ledger " + suffix, Broadcast: true, Date: 10,
	})
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	channelID := created.Channel.ID
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM notify_setting_events WHERE owner_user_id = $1`, owner.ID)
		_, _ = pool.Exec(ctx, `DELETE FROM channels WHERE id = $1`, channelID)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id = ANY($1::bigint[])`, []int64{owner.ID, member.ID})
	})
	if _, err := pool.Exec(ctx, `
INSERT INTO channel_member_events (channel_id, user_id, event_type, event_date, source_kind)
VALUES ($1, $2, 'join', 100, 'unknown'),
       ($1, $2, 'leave', 200, 'unknown'),
       ($1, $2, 'join', 300, 'unknown'),
       ($1, $2, 'join', 600, 'unknown')`, channelID, member.ID); err != nil {
		t.Fatalf("seed member events: %v", err)
	}
	deleted, err := channels.CompactExpiredChannelMemberEvents(ctx, 500, 100)
	if err != nil || deleted < 2 {
		t.Fatalf("compact member events = %d/%v, want at least 2", deleted, err)
	}
	var oldRows, latestRows, postCutoffRows int
	if err := pool.QueryRow(ctx, `
SELECT count(*) FILTER (WHERE event_date < 500)::int,
       count(*) FILTER (WHERE event_date = 300)::int,
       count(*) FILTER (WHERE event_date = 600)::int
FROM channel_member_events WHERE channel_id = $1 AND user_id = $2`, channelID, member.ID).Scan(&oldRows, &latestRows, &postCutoffRows); err != nil {
		t.Fatalf("count member events: %v", err)
	}
	if oldRows != 1 || latestRows != 1 || postCutoffRows != 1 {
		t.Fatalf("member events old/latest/post = %d/%d/%d, want 1/1/1", oldRows, latestRows, postCutoffRows)
	}

	passwordStore := NewPasswordStore(pool)
	peerScope := domain.NotifyScope{Kind: domain.NotifyScopePeer, Peer: domain.Peer{Type: domain.PeerTypeChannel, ID: channelID}}
	broadcastScope := domain.NotifyScope{Kind: domain.NotifyScopeBroadcasts}
	one := 1
	two := 2
	if err := passwordStore.SaveNotifySettingsAt(ctx, owner.ID, peerScope, domain.PeerNotifySettings{MuteUntil: &one}, 100); err != nil {
		t.Fatalf("save peer 100: %v", err)
	}
	if err := passwordStore.SaveNotifySettingsAt(ctx, owner.ID, peerScope, domain.PeerNotifySettings{MuteUntil: &two}, 200); err != nil {
		t.Fatalf("save peer 200: %v", err)
	}
	if err := passwordStore.SaveNotifySettingsAt(ctx, owner.ID, broadcastScope, domain.PeerNotifySettings{MuteUntil: &one}, 100); err != nil {
		t.Fatalf("save broadcast 100: %v", err)
	}
	if err := passwordStore.SaveNotifySettingsAt(ctx, owner.ID, broadcastScope, domain.PeerNotifySettings{MuteUntil: &two}, 200); err != nil {
		t.Fatalf("save broadcast 200: %v", err)
	}
	if err := passwordStore.SaveNotifySettingsAt(ctx, owner.ID, broadcastScope, domain.PeerNotifySettings{MuteUntil: &one}, 600); err != nil {
		t.Fatalf("save broadcast 600: %v", err)
	}
	deleted, err = passwordStore.CompactExpiredNotifySettingEvents(ctx, 500, 100)
	if err != nil || deleted < 2 {
		t.Fatalf("compact notify events = %d/%v, want at least 2", deleted, err)
	}
	var remaining int
	if err := pool.QueryRow(ctx, `
SELECT count(*)::int FROM notify_setting_events
WHERE owner_user_id = $1 AND event_date = 100`, owner.ID).Scan(&remaining); err != nil {
		t.Fatalf("count notify 100 events: %v", err)
	}
	if remaining != 0 {
		t.Fatalf("notify events at date 100 remaining = %d, want 0", remaining)
	}
	if err := pool.QueryRow(ctx, `
SELECT count(*)::int FROM notify_setting_events
WHERE owner_user_id = $1 AND event_date = 200`, owner.ID).Scan(&remaining); err != nil {
		t.Fatalf("count notify 200 events: %v", err)
	}
	if remaining != 2 {
		t.Fatalf("notify events at date 200 remaining = %d, want 2 preserved latest scopes", remaining)
	}
	var memberIndex, notifyRetentionIndex int
	if err := pool.QueryRow(ctx, `SELECT count(*)::int FROM pg_indexes WHERE tablename = 'channel_member_events' AND indexname = 'channel_member_events_user_idx'`).Scan(&memberIndex); err != nil {
		t.Fatalf("check member user index: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*)::int FROM pg_indexes WHERE tablename = 'notify_setting_events' AND indexname = 'notify_setting_events_retention_idx'`).Scan(&notifyRetentionIndex); err != nil {
		t.Fatalf("check notify retention index: %v", err)
	}
	if memberIndex != 1 || notifyRetentionIndex != 1 {
		t.Fatalf("indexes member=%d notify=%d, want both present", memberIndex, notifyRetentionIndex)
	}

	// Soft-deleted channels must not retain their stats event ledger forever:
	// compaction removes even recent rows for deleted channels.
	deletedCreated, err := channels.CreateChannel(ctx, domain.CreateChannelRequest{
		CreatorUserID: owner.ID, Title: "DeletedLedger " + suffix, Broadcast: true, Date: 10,
	})
	if err != nil {
		t.Fatalf("create deleted channel: %v", err)
	}
	deletedID := deletedCreated.Channel.ID
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM notify_setting_events WHERE owner_user_id = $1`, owner.ID)
		_, _ = pool.Exec(ctx, `DELETE FROM channels WHERE id = $1`, deletedID)
	})
	if _, err := pool.Exec(ctx, `
INSERT INTO channel_member_events (channel_id, user_id, event_type, event_date, source_kind)
VALUES ($1, $2, 'join', 600, 'unknown')`, deletedID, member.ID); err != nil {
		t.Fatalf("seed deleted channel member event: %v", err)
	}
	deletedScope := domain.NotifyScope{Kind: domain.NotifyScopePeer, Peer: domain.Peer{Type: domain.PeerTypeChannel, ID: deletedID}}
	if err := passwordStore.SaveNotifySettingsAt(ctx, owner.ID, deletedScope, domain.PeerNotifySettings{MuteUntil: &one}, 600); err != nil {
		t.Fatalf("seed deleted channel notify event: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE channels SET deleted = true WHERE id = $1`, deletedID); err != nil {
		t.Fatalf("soft delete channel: %v", err)
	}
	if _, err := channels.CompactExpiredChannelMemberEvents(ctx, 500, 100); err != nil {
		t.Fatalf("compact deleted channel member events: %v", err)
	}
	if _, err := passwordStore.CompactExpiredNotifySettingEvents(ctx, 500, 100); err != nil {
		t.Fatalf("compact deleted channel notify events: %v", err)
	}
	var deletedMemberRows, deletedNotifyRows int
	if err := pool.QueryRow(ctx, `SELECT count(*)::int FROM channel_member_events WHERE channel_id = $1`, deletedID).Scan(&deletedMemberRows); err != nil {
		t.Fatalf("count deleted channel member events: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*)::int FROM notify_setting_events WHERE owner_user_id = $1 AND peer_id = $2`, owner.ID, deletedID).Scan(&deletedNotifyRows); err != nil {
		t.Fatalf("count deleted channel notify events: %v", err)
	}
	if deletedMemberRows != 0 || deletedNotifyRows != 0 {
		t.Fatalf("deleted channel events member/notify = %d/%d, want 0/0", deletedMemberRows, deletedNotifyRows)
	}
}
