package postgres

import (
	"context"
	"testing"

	"telesrv/internal/domain"
	"telesrv/internal/store"
)

// TestTL237FeedSettingsSimBindStoresPostgres exercises the Layer 237 Postgres
// store paths: the feed settings/hidden-channel bookkeeping and the account
// SIM-bind state plus in-flight challenge.
func TestTL237FeedSettingsSimBindStoresPostgres(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()

	const (
		feedUser = int64(991237001)
		simbUser = int64(991237002)
	)
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM feed_settings WHERE user_id=$1`, feedUser)
		_, _ = pool.Exec(ctx, `DELETE FROM feed_hidden_channels WHERE user_id=$1`, feedUser)
		_, _ = pool.Exec(ctx, `DELETE FROM feed_news_channels WHERE user_id=$1`, feedUser)
		_, _ = pool.Exec(ctx, `DELETE FROM sim_bind_state WHERE user_id=$1`, simbUser)
		_, _ = pool.Exec(ctx, `DELETE FROM sim_bind_challenge WHERE user_id=$1`, simbUser)
	})

	feed := NewFeedStore(pool)
	if _, found, err := feed.GetFeedSettings(ctx, feedUser); err != nil || found {
		t.Fatalf("empty GetFeedSettings = found=%v err=%v", found, err)
	}
	settings := store.FeedSettings{
		UserID:                    feedUser,
		ExcludeArchive:            true,
		OpenAdded:                 true,
		ExpandedView:              true,
		FilterIDs:                 []int{2, 4},
		ForYouTranslateToLang:     "en",
		ForYouDoNotTranslateLangs: []string{"de", "fr"},
	}
	if err := feed.SetFeedSettings(ctx, settings); err != nil {
		t.Fatalf("SetFeedSettings: %v", err)
	}
	got, found, err := feed.GetFeedSettings(ctx, feedUser)
	if err != nil || !found {
		t.Fatalf("GetFeedSettings = found=%v err=%v", found, err)
	}
	if got.ExcludeArchive != true || !got.OpenAdded || !got.ExpandedView ||
		len(got.FilterIDs) != 2 || got.ForYouTranslateToLang != "en" || len(got.ForYouDoNotTranslateLangs) != 2 {
		t.Fatalf("settings round-trip = %+v", got)
	}
	// A brand-new user's default settings carry a nil do-not-translate list; the
	// write must not push SQL NULL into the NOT NULL text[] column.
	if err := feed.SetFeedSettings(ctx, store.FeedSettings{UserID: feedUser, FilterIDs: []int{}}); err != nil {
		t.Fatalf("SetFeedSettings(nil langs): %v", err)
	}
	if got, found, err := feed.GetFeedSettings(ctx, feedUser); err != nil || !found || len(got.ForYouDoNotTranslateLangs) != 0 {
		t.Fatalf("GetFeedSettings(nil langs) = %+v found=%v err=%v", got, found, err)
	}

	// The targeted setters touch only their own column(s); a regression in their
	// SQL (COALESCE / NOT NULL array handling) must not ship undetected. Re-seed
	// the full row first.
	if err := feed.SetFeedSettings(ctx, settings); err != nil {
		t.Fatalf("re-seed SetFeedSettings: %v", err)
	}
	if err := feed.SetFeedOpenAdded(ctx, feedUser, false); err != nil {
		t.Fatalf("SetFeedOpenAdded: %v", err)
	}
	if got, _, _ := feed.GetFeedSettings(ctx, feedUser); got.OpenAdded || !got.ExpandedView || got.ForYouTranslateToLang != "en" {
		t.Fatalf("SetFeedOpenAdded clobbered other fields: %+v", got)
	}
	if err := feed.SetFeedExpandedView(ctx, feedUser, false); err != nil {
		t.Fatalf("SetFeedExpandedView: %v", err)
	}
	if got, _, _ := feed.GetFeedSettings(ctx, feedUser); got.ExpandedView || got.ForYouTranslateToLang != "en" {
		t.Fatalf("SetFeedExpandedView clobbered other fields: %+v", got)
	}
	// A nil translateToLang / doNotTranslateLangs leaves that column unchanged; a
	// non-nil empty doNotTranslateLangs clears it.
	lang := "es"
	if err := feed.SetFeedForYouSettings(ctx, feedUser, &lang, nil); err != nil {
		t.Fatalf("SetFeedForYouSettings(lang, nil): %v", err)
	}
	if got, _, _ := feed.GetFeedSettings(ctx, feedUser); got.ForYouTranslateToLang != "es" || len(got.ForYouDoNotTranslateLangs) != 2 {
		t.Fatalf("SetFeedForYouSettings(nil langs) = %+v", got)
	}
	if err := feed.SetFeedForYouSettings(ctx, feedUser, nil, []string{}); err != nil {
		t.Fatalf("SetFeedForYouSettings(nil, empty): %v", err)
	}
	if got, _, _ := feed.GetFeedSettings(ctx, feedUser); got.ForYouTranslateToLang != "es" || len(got.ForYouDoNotTranslateLangs) != 0 {
		t.Fatalf("SetFeedForYouSettings(empty langs) = %+v", got)
	}
	// SetFeedSources writes only the source selection; a nil/empty filter_ids must
	// not push SQL NULL into the NOT NULL int[] column.
	if err := feed.SetFeedSources(ctx, feedUser, []int{0, 3}, true); err != nil {
		t.Fatalf("SetFeedSources: %v", err)
	}
	if got, _, _ := feed.GetFeedSettings(ctx, feedUser); len(got.FilterIDs) != 2 || got.FilterIDs[1] != 3 || !got.ExcludeArchive || got.ForYouTranslateToLang != "es" {
		t.Fatalf("SetFeedSources = %+v", got)
	}
	if err := feed.SetFeedSources(ctx, feedUser, nil, false); err != nil {
		t.Fatalf("SetFeedSources(nil): %v", err)
	}
	if got, _, _ := feed.GetFeedSettings(ctx, feedUser); len(got.FilterIDs) != 0 || got.ExcludeArchive {
		t.Fatalf("SetFeedSources(nil) = %+v", got)
	}

	peer := domain.Peer{Type: domain.PeerTypeChannel, ID: 555}
	if err := feed.SetFeedHiddenChannel(ctx, feedUser, peer, 100); err != nil {
		t.Fatalf("SetFeedHiddenChannel: %v", err)
	}
	if err := feed.SetFeedHiddenChannel(ctx, feedUser, peer, 200); err != nil {
		t.Fatalf("update hidden channel: %v", err)
	}
	hidden, err := feed.ListFeedHiddenChannels(ctx, feedUser, 100)
	if err != nil || len(hidden) != 1 || hidden[0].HiddenAt != 200 {
		t.Fatalf("ListFeedHiddenChannels = %+v err=%v", hidden, err)
	}
	if err := feed.DeleteFeedHiddenChannel(ctx, feedUser, peer); err != nil {
		t.Fatalf("DeleteFeedHiddenChannel: %v", err)
	}
	if hidden, _ := feed.ListFeedHiddenChannels(ctx, feedUser, 100); len(hidden) != 0 {
		t.Fatalf("hidden channels after delete = %+v", hidden)
	}
	// Channel deletion clears the hidden entry for every viewer.
	if err := feed.SetFeedHiddenChannel(ctx, feedUser, peer, 5); err != nil {
		t.Fatalf("re-set hidden channel: %v", err)
	}
	if err := feed.RemoveFeedHiddenChannelForChannel(ctx, peer.ID); err != nil {
		t.Fatalf("RemoveFeedHiddenChannelForChannel: %v", err)
	}
	if hidden, _ := feed.ListFeedHiddenChannels(ctx, feedUser, 100); len(hidden) != 0 {
		t.Fatalf("hidden channels after channel delete = %+v", hidden)
	}

	if err := feed.AddFeedNewsChannel(ctx, feedUser, 777, 100); err != nil {
		t.Fatalf("AddFeedNewsChannel: %v", err)
	}
	if err := feed.AddFeedNewsChannel(ctx, feedUser, 777, 200); err != nil {
		t.Fatalf("update feed news channel: %v", err)
	}
	news, err := feed.ListFeedNewsChannels(ctx, feedUser, 100)
	if err != nil || len(news) != 1 || news[0].ChannelID != 777 || news[0].AddedAt != 200 {
		t.Fatalf("ListFeedNewsChannels = %+v err=%v", news, err)
	}
	if added, err := feed.IsFeedNewsChannel(ctx, feedUser, 777); err != nil || !added {
		t.Fatalf("IsFeedNewsChannel = %v err=%v", added, err)
	}
	if err := feed.RemoveFeedNewsChannel(ctx, feedUser, 777); err != nil {
		t.Fatalf("RemoveFeedNewsChannel: %v", err)
	}
	if news, _ := feed.ListFeedNewsChannels(ctx, feedUser, 100); len(news) != 0 {
		t.Fatalf("news channels after remove = %+v", news)
	}

	simb := NewSIMBindStore(pool)
	if _, found, err := simb.GetSIMBindState(ctx, simbUser); err != nil || found {
		t.Fatalf("empty GetSIMBindState = found=%v err=%v", found, err)
	}
	state := domain.SIMBindState{UserID: simbUser, Bound: true, Primary: true, UntilDate: 42}
	if err := simb.SetSIMBindState(ctx, state); err != nil {
		t.Fatalf("SetSIMBindState: %v", err)
	}
	if got, found, err := simb.GetSIMBindState(ctx, simbUser); err != nil || !found || !got.Bound || !got.Primary || got.UntilDate != 42 {
		t.Fatalf("GetSIMBindState = %+v found=%v err=%v", got, found, err)
	}

	challenge := domain.SIMBindChallenge{UserID: simbUser, Token: "tok", PhoneCodeHash: "hash", Expires: 99, Numbers: []string{"1"}}
	if err := simb.SetSIMBindChallenge(ctx, challenge); err != nil {
		t.Fatalf("SetSIMBindChallenge: %v", err)
	}
	// The incoming requestSimBind flow leaves Numbers nil; the write must not
	// push SQL NULL into the NOT NULL text[] column.
	if err := simb.SetSIMBindChallenge(ctx, domain.SIMBindChallenge{UserID: simbUser, PhoneCodeHash: "hash2", Expires: 99}); err != nil {
		t.Fatalf("SetSIMBindChallenge(nil numbers): %v", err)
	}
	challenge.Numbers = []string{"1"}
	if err := simb.SetSIMBindChallenge(ctx, challenge); err != nil {
		t.Fatalf("re-set SIMBindChallenge: %v", err)
	}
	if got, found, err := simb.GetSIMBindChallenge(ctx, simbUser, store.SIMBindMatchToken); err != nil || !found || got.Token != "tok" || len(got.Numbers) != 1 {
		t.Fatalf("GetSIMBindChallenge = %+v found=%v err=%v", got, found, err)
	}
	// Failed attempts increment atomically for the matching challenge; a stale
	// match must not touch it.
	if attempts, found, err := simb.IncrementSIMBindChallengeAttempts(ctx, simbUser, store.SIMBindMatchToken, "wrong"); err != nil || found {
		t.Fatalf("increment wrong match = %d found=%v err=%v, want found=false", attempts, found, err)
	}
	if attempts, found, err := simb.IncrementSIMBindChallengeAttempts(ctx, simbUser, store.SIMBindMatchToken, "tok"); err != nil || !found || attempts != 1 {
		t.Fatalf("IncrementSIMBindChallengeAttempts = %d found=%v err=%v", attempts, found, err)
	}
	// A wrong match must not consume the challenge, and a matching one consumes it
	// exactly once.
	if _, found, err := simb.ConsumeSIMBindChallenge(ctx, simbUser, store.SIMBindMatchToken, "wrong"); err != nil || found {
		t.Fatalf("consume wrong token = found=%v err=%v, want false", found, err)
	}
	consumed, found, err := simb.ConsumeSIMBindChallenge(ctx, simbUser, store.SIMBindMatchToken, "tok")
	if err != nil || !found || consumed.Token != "tok" || consumed.Attempts != 1 {
		t.Fatalf("ConsumeSIMBindChallenge = %+v found=%v err=%v", consumed, found, err)
	}
	if _, found, _ := simb.ConsumeSIMBindChallenge(ctx, simbUser, store.SIMBindMatchToken, "tok"); found {
		t.Fatal("challenge consumed twice")
	}
	// Re-seed and delete by identity: a stale delete must not clear it.
	if err := simb.SetSIMBindChallenge(ctx, domain.SIMBindChallenge{UserID: simbUser, Token: "tok2", Expires: 99}); err != nil {
		t.Fatalf("re-set SIMBindChallenge: %v", err)
	}
	if err := simb.DeleteSIMBindChallenge(ctx, simbUser, store.SIMBindMatchToken, "tok"); err != nil {
		t.Fatalf("DeleteSIMBindChallenge(stale): %v", err)
	}
	if _, found, _ := simb.GetSIMBindChallenge(ctx, simbUser, store.SIMBindMatchToken); !found {
		t.Fatal("stale delete cleared a reissued challenge")
	}
	if err := simb.DeleteSIMBindChallenge(ctx, simbUser, store.SIMBindMatchToken, "tok2"); err != nil {
		t.Fatalf("DeleteSIMBindChallenge: %v", err)
	}
	if _, found, _ := simb.GetSIMBindChallenge(ctx, simbUser, store.SIMBindMatchToken); found {
		t.Fatal("challenge still present after delete")
	}
	// A client-reported SIM change weakens the bound state without touching the
	// bind fields.
	if err := simb.MarkSIMBindWeak(ctx, simbUser); err != nil {
		t.Fatalf("MarkSIMBindWeak: %v", err)
	}
	if got, found, err := simb.GetSIMBindState(ctx, simbUser); err != nil || !found || !got.Weak || !got.Bound || !got.Primary || got.UntilDate != 42 {
		t.Fatalf("GetSIMBindState after weak = %+v found=%v err=%v", got, found, err)
	}
	// A non-primary bind must not overwrite the recorded primary auth key.
	if err := simb.MarkSIMBindBound(ctx, simbUser, true, "aa"); err != nil {
		t.Fatalf("MarkSIMBindBound(primary): %v", err)
	}
	if err := simb.MarkSIMBindBound(ctx, simbUser, false, "bb"); err != nil {
		t.Fatalf("MarkSIMBindBound(non-primary): %v", err)
	}
	if got, _, _ := simb.GetSIMBindState(ctx, simbUser); got.PrimaryAuthKey != "aa" || !got.Primary {
		t.Fatalf("non-primary bind overwrote primary auth key: %+v", got)
	}
}
