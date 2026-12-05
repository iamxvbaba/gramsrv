package postgres

import (
	"context"
	"testing"

	"telesrv/internal/domain"
	"telesrv/internal/store"
)

// TestTL236FeedPeerSpamProfileWidgetStoresPostgres exercises the Layer 235/236
// Postgres store paths that have no other integration coverage: the feed
// bookkeeping, the per-viewer peer-spam marking, and the bot profile widget
// (including the nil-payload case bots.editProfileWidgetData produces).
func TestTL236FeedPeerSpamProfileWidgetStoresPostgres(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()

	const (
		feedUser = int64(991236001)
		spamUser = int64(991236002)
		botID    = int64(991236003)
		viewerID = int64(991236004)
	)
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM feed_read_state WHERE user_id=$1`, feedUser)
		_, _ = pool.Exec(ctx, `DELETE FROM feed_post_feedback WHERE user_id=$1`, feedUser)
		_, _ = pool.Exec(ctx, `DELETE FROM feed_interest_categories WHERE user_id=$1`, feedUser)
		_, _ = pool.Exec(ctx, `DELETE FROM peer_spam WHERE user_id=$1`, spamUser)
		_, _ = pool.Exec(ctx, `DELETE FROM bot_profile_widgets WHERE bot_user_id=$1`, botID)
		_, _ = pool.Exec(ctx, `DELETE FROM bot_profile_widget_chat_data WHERE bot_user_id=$1`, botID)
	})

	peer := domain.Peer{Type: domain.PeerTypeUser, ID: 7}

	feed := NewFeedStore(pool)
	if err := feed.SetFeedReadState(ctx, store.FeedReadState{UserID: feedUser, FilterID: 0, Date: 100, Peer: peer, MsgID: 5}); err != nil {
		t.Fatalf("SetFeedReadState: %v", err)
	}
	got, found, err := feed.GetFeedReadState(ctx, feedUser, 0)
	if err != nil || !found || got.Date != 100 || got.Peer != peer || got.MsgID != 5 {
		t.Fatalf("GetFeedReadState = %+v found=%v err=%v", got, found, err)
	}
	if _, found, err := feed.GetFeedReadState(ctx, feedUser, 9); err != nil || found {
		t.Fatalf("missing read state = found=%v err=%v", found, err)
	}
	if err := feed.SetFeedPostFeedback(ctx, feedUser, peer, 5, store.FeedFeedbackLike); err != nil {
		t.Fatalf("SetFeedPostFeedback: %v", err)
	}
	kind, ok, err := feed.GetFeedPostFeedback(ctx, feedUser, peer, 5)
	if err != nil || !ok || kind != store.FeedFeedbackLike {
		t.Fatalf("GetFeedPostFeedback = %v %v %v", kind, ok, err)
	}
	if err := feed.SetFeedPostFeedback(ctx, feedUser, peer, 5, store.FeedFeedbackDislike); err != nil {
		t.Fatalf("update feedback: %v", err)
	}
	if kind, _, _ = feed.GetFeedPostFeedback(ctx, feedUser, peer, 5); kind != store.FeedFeedbackDislike {
		t.Fatalf("feedback after update = %v", kind)
	}
	if err := feed.SetFeedInterestCategories(ctx, feedUser, []int{1, 3}); err != nil {
		t.Fatalf("SetFeedInterestCategories: %v", err)
	}
	if ids, err := feed.GetFeedInterestCategories(ctx, feedUser); err != nil || len(ids) != 2 {
		t.Fatalf("GetFeedInterestCategories = %v %v", ids, err)
	}

	spam := NewPeerSpamStore(pool)
	if err := spam.SetPeerSpam(ctx, spamUser, peer, true); err != nil {
		t.Fatalf("SetPeerSpam: %v", err)
	}
	marked, err := spam.PeerSpamFor(ctx, spamUser, []domain.Peer{peer, {Type: domain.PeerTypeUser, ID: 8}})
	if err != nil || !marked[peer] {
		t.Fatalf("PeerSpamFor = %v %v", marked, err)
	}
	if err := spam.SetPeerSpam(ctx, spamUser, peer, false); err != nil {
		t.Fatalf("clear spam: %v", err)
	}
	if cleared, err := spam.PeerSpamFor(ctx, spamUser, []domain.Peer{peer}); err != nil || cleared[peer] {
		t.Fatalf("cleared PeerSpamFor = %v %v", cleared, err)
	}

	// A nil payload is what bots.editProfileWidgetData produces; it must persist
	// as the empty blob rather than violating the NOT NULL column.
	widgets := NewWidgetStore(pool)
	if err := widgets.UpsertProfileWidget(ctx, domain.BotProfileWidget{BotUserID: botID, CanQuery: true, PublicData: "pd", PublicDataHash: 123, CacheTime: 60}); err != nil {
		t.Fatalf("UpsertProfileWidget: %v", err)
	}
	widget, found, err := widgets.GetProfileWidget(ctx, botID)
	if err != nil || !found || widget.PublicData != "pd" || widget.PublicDataHash != 123 || !widget.CanQuery {
		t.Fatalf("GetProfileWidget = %+v found=%v err=%v", widget, found, err)
	}
	if err := widgets.UpsertProfileWidgetChatData(ctx, botID, viewerID, "cd"); err != nil {
		t.Fatalf("UpsertProfileWidgetChatData: %v", err)
	}
	if chatData, found, err := widgets.GetProfileWidgetChatData(ctx, botID, viewerID); err != nil || !found || chatData != "cd" {
		t.Fatalf("GetProfileWidgetChatData = %q found=%v err=%v", chatData, found, err)
	}
}

// TestTL236BotSettingsPartialUpdatePostgres covers the COALESCE(sqlc.narg(...))
// partial-update SQL for bots.setBotSettings, which the memory store cannot
// exercise: a partial update must preserve unrelated columns and an explicit
// false must clear only that bit.
func TestTL236BotSettingsPartialUpdatePostgres(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	suffix := randomSuffix(t)
	users := NewUserStore(pool)
	bots := NewBotStore(pool)

	owner, err := users.Create(ctx, domain.User{AccessHash: 991236102, Phone: "+1888" + suffix + "77", FirstName: "Owner"})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	botUser, _, err := bots.CreateBotAccount(ctx,
		domain.User{AccessHash: 991236101, FirstName: "Settings Bot", Username: "settings_" + suffix + "_bot"},
		domain.BotProfile{OwnerUserID: owner.ID, TokenSecret: "secret_" + suffix})
	if err != nil {
		t.Fatalf("CreateBotAccount: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM bots WHERE bot_user_id=$1 OR owner_user_id=$2`, botUser.ID, owner.ID)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id = ANY($1::bigint[])`, []int64{owner.ID, botUser.ID})
	})

	// A new bot keeps the legacy bot_business default (migration default true).
	profile, found, err := bots.GetBot(ctx, botUser.ID)
	if err != nil || !found {
		t.Fatalf("BotInfo: found=%v err=%v", found, err)
	}
	if !profile.Business {
		t.Fatal("new bot lost the bot_business default")
	}

	// Partial update: set guestchat only; business must survive.
	if _, err := bots.UpdateBotSettings(ctx, botUser.ID, domain.BotSettingsUpdate{SetGuestchat: true, Guestchat: true}); err != nil {
		t.Fatalf("partial UpdateBotSettings: %v", err)
	}
	profile, _, _ = bots.GetBot(ctx, botUser.ID)
	if !profile.Guestchat || !profile.Business {
		t.Fatalf("partial update = %+v, want guestchat set and business preserved", profile)
	}

	// Explicit false clears only that bit.
	if _, err := bots.UpdateBotSettings(ctx, botUser.ID, domain.BotSettingsUpdate{SetBusiness: true, Business: false}); err != nil {
		t.Fatalf("clear UpdateBotSettings: %v", err)
	}
	profile, _, _ = bots.GetBot(ctx, botUser.ID)
	if profile.Business || !profile.Guestchat {
		t.Fatalf("cleared update = %+v, want business cleared and guestchat preserved", profile)
	}
}
