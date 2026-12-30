package postgres

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"testing"
	"time"

	"telesrv/internal/domain"
)

func TestMediaStoreGetDocumentByHashPostgres(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	store := NewMediaStore(pool)
	suffix := randomSuffix(t)
	docID := int64(9_100_000_000_000_000_500 + int64(len(suffix)))
	orphanID := docID - 1
	setID := docID + 10_000
	blob := postgresTestBlob(fmt.Sprintf("doc:%d", docID), "document-by-hash-"+suffix, 321, "image/webp")
	orphanBlob := blob
	orphanBlob.LocationKey = fmt.Sprintf("doc:%d", orphanID)
	privateBlob := postgresTestBlob(fmt.Sprintf("doc:%d", docID+1), "document-private-"+suffix, 321, "application/octet-stream")
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM file_blobs WHERE location_key = ANY($1::text[])`,
			[]string{blob.LocationKey, orphanBlob.LocationKey, privateBlob.LocationKey})
		_, _ = pool.Exec(context.Background(), `DELETE FROM documents WHERE id = ANY($1::bigint[])`, []int64{docID, docID + 1})
		_, _ = pool.Exec(context.Background(), `DELETE FROM sticker_sets WHERE id = $1`, setID)
	})
	if err := store.PutFileBlob(ctx, orphanBlob); err != nil {
		t.Fatalf("put orphan blob: %v", err)
	}
	if err := store.PutFileBlob(ctx, blob); err != nil {
		t.Fatalf("put blob: %v", err)
	}
	if err := store.PutFileBlob(ctx, privateBlob); err != nil {
		t.Fatalf("put private blob: %v", err)
	}
	doc := domain.Document{
		ID: docID, AccessHash: 501, DCID: 2, MimeType: "image/webp", Size: 321, Date: 1700000000,
		Attributes: []domain.DocumentAttribute{{Kind: domain.DocAttrSticker, StickerSetID: setID, Alt: "ðŸ™‚"}},
	}
	if err := store.PutDocument(ctx, doc); err != nil {
		t.Fatalf("put document: %v", err)
	}
	privateDoc := domain.Document{
		ID: docID + 1, AccessHash: 502, DCID: 2, MimeType: "application/octet-stream", Size: 321, Date: 1700000000,
		Attributes: []domain.DocumentAttribute{{Kind: domain.DocAttrFilename, FileName: "private.bin"}},
	}
	if err := store.PutDocument(ctx, privateDoc); err != nil {
		t.Fatalf("put private document: %v", err)
	}
	if err := store.PutStickerSet(ctx, domain.StickerSet{
		ID: setID, AccessHash: 5010, ShortName: "reviewhashpack" + suffix, Title: "Review Hash", Count: 1,
		Kind: domain.StickerSetKindStickers, DocumentIDs: []int64{docID},
	}); err != nil {
		t.Fatalf("put sticker set: %v", err)
	}
	// The orphan row sorts before the valid doc id (same length here) but its
	// documents row is gone, so the valid sticker must still resolve.
	got, found, err := store.GetDocumentByHash(ctx, blob.SHA256, blob.Size, blob.MimeType)
	if err != nil || !found || got.ID != docID || len(got.Attributes) != 1 {
		t.Fatalf("GetDocumentByHash = %+v found=%v err=%v, want document %d", got, found, err, docID)
	}
	wrong := make([]byte, sha256.Size)
	wrong[0] = 0x7f
	if _, found, err := store.GetDocumentByHash(ctx, wrong, blob.Size, blob.MimeType); err != nil || found {
		t.Fatalf("GetDocumentByHash wrong digest = found:%v err=%v, want not found", found, err)
	}
	if _, found, err := store.GetDocumentByHash(ctx, privateBlob.SHA256, privateBlob.Size, privateBlob.MimeType); err != nil || found {
		t.Fatalf("private GetDocumentByHash = found:%v err:%v, want not found", found, err)
	}
}

func TestRefreshChannelStatsRollupsInvalidChannelLeavesNoLeasePostgres(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	channels := NewChannelStore(pool)
	channelID := int64(9_120_000_000_000_000_000 + int64(len(randomSuffix(t))))
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM channel_stats_rollup_leases WHERE lease_key LIKE $1`, fmt.Sprintf("stats_rollup:%d:%%", channelID))
	})
	_, err := channels.RefreshChannelStatsRollups(ctx, domain.ChannelStatsRollupRefreshRequest{
		ChannelID: channelID,
		Period:    domain.StatsPeriod{MinDate: 1_700_006_400, MaxDate: 1_700_006_400 + 86400},
		Owner:     "review-worker",
		LeaseTTL:  60,
		Now:       1_700_010_000,
	})
	if err == nil {
		t.Fatal("invalid channel rollup succeeded, want error")
	}
	var leases int
	if err := pool.QueryRow(ctx, `SELECT count(*)::int FROM channel_stats_rollup_leases WHERE lease_key LIKE $1`,
		fmt.Sprintf("stats_rollup:%d:%%", channelID)).Scan(&leases); err != nil {
		t.Fatalf("count leases: %v", err)
	}
	if leases != 0 {
		t.Fatalf("invalid channel rollup leases = %d, want 0", leases)
	}
}

func TestPrivacyStoreMutatePrivacyRulesPostgres(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	users := NewUserStore(pool)
	user, err := users.Create(ctx, domain.User{AccessHash: 7301, Phone: "+1771" + randomSuffix(t) + "03", FirstName: "MutatePrivacy"})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM account_privacy_rules WHERE owner_user_id = $1`, user.ID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM users WHERE id = $1`, user.ID)
	})
	store := NewPrivacyStore(pool)
	key := domain.PrivacyKeyPhoneNumber
	out, changed, err := store.MutatePrivacyRules(ctx, user.ID, key, func(current domain.PrivacyRules) (domain.PrivacyRules, bool, error) {
		current.Rules = []domain.PrivacyRule{{Kind: domain.PrivacyRuleAllowUsers, UserIDs: []int64{7}}}
		return current, true, nil
	})
	if err != nil || !changed || len(out.Rules) != 1 || out.Rules[0].Kind != domain.PrivacyRuleAllowUsers {
		t.Fatalf("mutate privacy rules = %+v changed=%v err=%v", out, changed, err)
	}
	stored, found, err := store.GetPrivacyRules(ctx, user.ID, key)
	if err != nil || !found || len(stored.Rules) != 1 || len(stored.Rules[0].UserIDs) != 1 || stored.Rules[0].UserIDs[0] != 7 {
		t.Fatalf("stored privacy rules = %+v found=%v err=%v", stored, found, err)
	}
	if _, changed, err := store.MutatePrivacyRules(ctx, user.ID, key, func(current domain.PrivacyRules) (domain.PrivacyRules, bool, error) {
		return current, false, nil
	}); err != nil || changed {
		t.Fatalf("no-op mutation changed=%v err=%v, want false,nil", changed, err)
	}
}

func TestMessageTranscriptionRateFeedbackPostgres(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	store := NewMessageTranscriptionStore(pool)
	docID := int64(9_130_000_000_000_000_000 + int64(len(randomSuffix(t))))
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM message_transcriptions WHERE document_id = $1`, docID)
	})
	if _, created, err := store.CreateTranscriptionPending(ctx, domain.PendingTranscriptionRequest{
		DocumentID: docID, TranscriptionID: docID + 77, RequestedBy: 11,
		Peer: domain.Peer{Type: domain.PeerTypeUser, ID: 22}, MsgID: 5,
	}); err != nil || !created {
		t.Fatalf("create transcription pending created=%v err=%v", created, err)
	}
	if err := store.MarkTranscriptionDone(ctx, docID, "hello", nil); err != nil {
		t.Fatalf("mark transcription done: %v", err)
	}
	if found, err := store.RateTranscription(ctx, docID+77, true); err != nil || !found {
		t.Fatalf("rate transcription found=%v err=%v, want true,nil", found, err)
	}
	got, found, err := store.GetTranscription(ctx, docID)
	if err != nil || !found || got.FeedbackGood == nil || !*got.FeedbackGood {
		t.Fatalf("transcription after rate = %+v found=%v err=%v, want feedback_good=true", got, found, err)
	}
	if found, err := store.RateTranscription(ctx, docID+999, true); err != nil || found {
		t.Fatalf("missing transcription rate found=%v err=%v, want false,nil", found, err)
	}
}

func TestPurgeDeletedBotPrivateStateStatementsPostgres(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	users := NewUserStore(pool)
	user, err := users.Create(ctx, domain.User{AccessHash: 7401, Phone: "+1888" + randomSuffix(t) + "04", FirstName: "PurgeState"})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM users WHERE id = $1`, user.ID)
	})
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer tx.Rollback(ctx)
	for _, stmt := range []string{
		`INSERT INTO peer_spam (user_id, peer_type, peer_id) VALUES ($1, 'user', 99)`,
		`INSERT INTO feed_settings (user_id) VALUES ($1)`,
		`INSERT INTO feed_hidden_channels (user_id, peer_type, peer_id) VALUES ($1, 'channel', 99)`,
		`INSERT INTO feed_news_channels (user_id, channel_id) VALUES ($1, 99)`,
		`INSERT INTO feed_read_state (user_id, filter_id) VALUES ($1, 1)`,
		`INSERT INTO feed_post_feedback (user_id, peer_type, peer_id, msg_id, kind) VALUES ($1, 'channel', 99, 1, 'like')`,
		`INSERT INTO feed_interest_categories (user_id) VALUES ($1)`,
		`INSERT INTO bot_profile_widgets (bot_user_id) VALUES ($1)`,
		`INSERT INTO bot_profile_widget_chat_data (bot_user_id, user_id) VALUES ($1, $1)`,
		`INSERT INTO bot_api_webhooks (bot_user_id, url) VALUES ($1, 'https://bot.example/hook')`,
		`INSERT INTO bot_widgets (widget_id, bot_user_id) VALUES ($1, $1)`,
		`INSERT INTO bot_invoice_links (slug, bot_user_id, amount, date) VALUES ('purge-review-link', $1, 1, 1)`,
		`INSERT INTO bot_invoices (bot_user_id, chat_id, message_id, amount, date) VALUES ($1, 1, 1, 1, 1)`,
		`INSERT INTO serverless_apps (app_id, bot_id, secret) VALUES ('purge-review-test', $1, 'secret')`,
		`INSERT INTO serverless_modules (app_id, name, source) SELECT 'purge-review-test', 'main', 'export default {}' WHERE $1::bigint >= 0`,
		`INSERT INTO serverless_bundles (app_id, hash, manifest, expires_at) SELECT 'purge-review-test', 'h', '{}'::jsonb, now() WHERE $1::bigint >= 0`,
		`INSERT INTO serverless_blobs (app_id, hash, data) SELECT 'purge-review-test', 'h', 'x'::bytea WHERE $1::bigint >= 0`,
		`INSERT INTO sim_bind_state (user_id) VALUES ($1)`,
		`INSERT INTO sim_bind_challenge (user_id, kind) VALUES ($1, 'code')`,
		`INSERT INTO help_support_info (user_id, message) VALUES ($1, 'support')`,
		`INSERT INTO featured_sticker_reads (user_id, set_id) VALUES ($1, 123)`,
	} {
		if _, err := tx.Exec(ctx, stmt, user.ID); err != nil {
			t.Fatalf("seed purge table (%s): %v", stmt, err)
		}
	}
	if err := purgeDeletedBotPrivateState(ctx, tx, user.ID, time.Now().UTC()); err != nil {
		t.Fatalf("purgeDeletedBotPrivateState: %v", err)
	}
	for _, table := range []string{
		"peer_spam", "feed_settings", "feed_hidden_channels", "feed_news_channels",
		"feed_read_state", "feed_post_feedback", "feed_interest_categories",
		"sim_bind_state", "sim_bind_challenge", "help_support_info", "featured_sticker_reads",
	} {
		var count int
		if err := tx.QueryRow(ctx, `SELECT count(*)::int FROM `+table+` WHERE user_id = $1`, user.ID).Scan(&count); err != nil {
			t.Fatalf("count %s after purge: %v", table, err)
		}
		if count != 0 {
			t.Fatalf("%s rows after purge = %d, want 0", table, count)
		}
	}
	for _, check := range []struct {
		table string
		query string
	}{
		{"bot_profile_widgets", `SELECT count(*)::int FROM bot_profile_widgets WHERE bot_user_id = $1`},
		{"bot_profile_widget_chat_data", `SELECT count(*)::int FROM bot_profile_widget_chat_data WHERE bot_user_id = $1 OR user_id = $1`},
		{"bot_api_webhooks", `SELECT count(*)::int FROM bot_api_webhooks WHERE bot_user_id = $1`},
		{"bot_widgets", `SELECT count(*)::int FROM bot_widgets WHERE bot_user_id = $1`},
		{"bot_invoice_links", `SELECT count(*)::int FROM bot_invoice_links WHERE bot_user_id = $1 OR payer_user_id = $1`},
		{"bot_invoices", `SELECT count(*)::int FROM bot_invoices WHERE bot_user_id = $1 OR payer_user_id = $1`},
		{"serverless_apps", `SELECT count(*)::int FROM serverless_apps WHERE bot_id = $1`},
		{"serverless_modules", `SELECT count(*)::int FROM serverless_modules WHERE app_id = 'purge-review-test' AND $1::bigint >= 0`},
		{"serverless_bundles", `SELECT count(*)::int FROM serverless_bundles WHERE app_id = 'purge-review-test' AND $1::bigint >= 0`},
		{"serverless_blobs", `SELECT count(*)::int FROM serverless_blobs WHERE app_id = 'purge-review-test' AND $1::bigint >= 0`},
	} {
		var count int
		if err := tx.QueryRow(ctx, check.query, user.ID).Scan(&count); err != nil {
			t.Fatalf("count %s after purge: %v", check.table, err)
		}
		if count != 0 {
			t.Fatalf("%s rows after purge = %d, want 0", check.table, count)
		}
	}
}

func TestFeaturedStickerReadStorePostgres(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	users := NewUserStore(pool)
	user, err := users.Create(ctx, domain.User{AccessHash: 7501, Phone: "+1889" + randomSuffix(t) + "05", FirstName: "FeaturedReads"})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM featured_sticker_reads WHERE user_id = $1`, user.ID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM users WHERE id = $1`, user.ID)
	})
	store := NewFeaturedStickerReadStore(pool)
	if err := store.MarkFeaturedStickersRead(ctx, user.ID, []int64{10, 20, 10}); err != nil {
		t.Fatalf("mark featured stickers read: %v", err)
	}
	ids, err := store.ListFeaturedStickerReadIDs(ctx, user.ID, 10)
	if err != nil {
		t.Fatalf("list featured sticker reads: %v", err)
	}
	seen := map[int64]bool{}
	for _, id := range ids {
		seen[id] = true
	}
	if len(ids) != 2 || !seen[10] || !seen[20] {
		t.Fatalf("featured sticker reads = %v, want {10,20}", ids)
	}
	limited, err := store.ListFeaturedStickerReadIDs(ctx, user.ID, 1)
	if err != nil || len(limited) != 1 {
		t.Fatalf("limited featured sticker reads = %v err=%v, want one id", limited, err)
	}
}

func TestChannelForumGeneralReplyPlacementAndQueriesPostgres(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	suffix := randomSuffix(t)
	users := NewUserStore(pool)
	owner, err := users.Create(ctx, domain.User{AccessHash: 7511, Phone: "+1889" + suffix + "06", FirstName: "GeneralOwner"})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	member, err := users.Create(ctx, domain.User{AccessHash: 7512, Phone: "+1889" + suffix + "07", FirstName: "GeneralMember"})
	if err != nil {
		t.Fatalf("create member: %v", err)
	}
	var channelID int64
	t.Cleanup(func() {
		if channelID != 0 {
			_, _ = pool.Exec(context.Background(), `DELETE FROM channels WHERE id = $1`, channelID)
		}
		_, _ = pool.Exec(context.Background(), `DELETE FROM users WHERE id = ANY($1::bigint[])`, []int64{owner.ID, member.ID})
	})
	channels := NewChannelStore(pool)
	created, err := channels.CreateChannel(ctx, domain.CreateChannelRequest{
		CreatorUserID: owner.ID, Title: "General Replies " + suffix, Megagroup: true, Forum: true,
		MemberUserIDs: []int64{member.ID}, Date: 1700004100,
	})
	if err != nil {
		t.Fatalf("create forum: %v", err)
	}
	channelID = created.Channel.ID
	topicA, err := channels.CreateForumTopic(ctx, domain.CreateChannelForumTopicRequest{
		UserID: owner.ID, ChannelID: channelID, RandomID: 771001, Title: "Topic A", Date: 1700004101,
	})
	if err != nil {
		t.Fatalf("create topic: %v", err)
	}
	channelPeer := domain.Peer{Type: domain.PeerTypeChannel, ID: channelID}
	root, err := channels.SendChannelMessage(ctx, domain.SendChannelMessageRequest{
		UserID: member.ID, ChannelID: channelID, RandomID: 771010, Message: "general root", Date: 1700004102,
	})
	if err != nil {
		t.Fatalf("send general root: %v", err)
	}
	reply, err := channels.SendChannelMessage(ctx, domain.SendChannelMessageRequest{
		UserID: owner.ID, ChannelID: channelID, RandomID: 771011, Message: "general reply", Date: 1700004103,
		ReplyTo: &domain.MessageReply{MessageID: root.Message.ID, Peer: channelPeer},
		Media: &domain.MessageMedia{
			Kind:  domain.MessageMediaKindPhoto,
			Photo: &domain.Photo{ID: 771122, AccessHash: 7711, DCID: 2, Sizes: []domain.PhotoSize{{Kind: domain.PhotoSizeKindDefault, Type: "m", W: 10, H: 10, Size: 10}}},
		},
	})
	if err != nil {
		t.Fatalf("send general reply: %v", err)
	}
	if reply.Message.ReplyTo == nil || reply.Message.ReplyTo.TopMessageID != 0 || reply.Message.ReplyTo.ForumTopic {
		t.Fatalf("general reply placement = %+v, want topic-less General reply", reply.Message.ReplyTo)
	}
	var storedTop int
	if err := pool.QueryRow(ctx, `SELECT reply_to_top_id FROM channel_messages WHERE channel_id = $1 AND id = $2`,
		channelID, reply.Message.ID).Scan(&storedTop); err != nil || storedTop != 0 {
		t.Fatalf("stored reply_to_top_id = %d err=%v, want 0", storedTop, err)
	}
	var mentionTop int
	if err := pool.QueryRow(ctx, `SELECT top_message_id FROM channel_unread_mentions WHERE user_id = $1 AND channel_id = $2 AND message_id = $3`,
		member.ID, channelID, reply.Message.ID).Scan(&mentionTop); err != nil || mentionTop != 0 {
		t.Fatalf("General reply mention top_message_id = %d err=%v, want 0", mentionTop, err)
	}
	mentions, err := channels.ListChannelUnreadMentions(ctx, member.ID, domain.ChannelUnreadMentionsFilter{
		ChannelID: channelID, TopMsgID: domain.ForumGeneralTopicID, Limit: 10,
	})
	if err != nil {
		t.Fatalf("list general mentions: %v", err)
	}
	if mentions.Count != 1 || len(mentions.Messages) != 1 || mentions.Messages[0].ID != reply.Message.ID {
		t.Fatalf("General mentions = count %d messages %+v, want reply %d", mentions.Count, mentions.Messages, reply.Message.ID)
	}
	media, err := channels.SearchChannelMedia(ctx, member.ID, channelID, domain.MediaSearchRequest{
		Categories: []domain.MediaCategory{domain.MediaCategoryPhoto},
		TopMsgID:   domain.ForumGeneralTopicID,
		Limit:      10,
	})
	if err != nil {
		t.Fatalf("search general media: %v", err)
	}
	if media.Count != 1 || len(media.Messages) != 1 || media.Messages[0].ID != reply.Message.ID {
		t.Fatalf("General media search = count %d messages %+v, want reply %d", media.Count, media.Messages, reply.Message.ID)
	}
	// A General reply whose reply_to_msg_id happens to equal a topic root must
	// not be attributed to that topic by unread-reaction counters.
	legacyGeneral, err := channels.SendChannelMessage(ctx, domain.SendChannelMessageRequest{
		UserID: member.ID, ChannelID: channelID, RandomID: 771012, Message: "legacy general", Date: 1700004104,
	})
	if err != nil {
		t.Fatalf("send legacy general: %v", err)
	}
	if _, err := pool.Exec(ctx, `
UPDATE channel_messages
SET reply_to_msg_id = $2, reply_to_top_id = 0
WHERE channel_id = $1 AND id = $3`, channelID, topicA.Topic.TopicID, legacyGeneral.Message.ID); err != nil {
		t.Fatalf("shape legacy general row: %v", err)
	}
	if _, err := channels.SetChannelMessageReactions(ctx, domain.SetChannelMessageReactionsRequest{
		UserID:    owner.ID,
		ChannelID: channelID,
		MessageID: legacyGeneral.Message.ID,
		Reactions: []domain.MessageReaction{{Type: domain.MessageReactionEmoji, Emoticon: "\U0001f525"}},
		Date:      1700004105,
	}); err != nil {
		t.Fatalf("react to general reply: %v", err)
	}
	topics, err := channels.ListForumTopics(ctx, member.ID, domain.ChannelForumTopicFilter{ChannelID: channelID, Limit: 10})
	if err != nil {
		t.Fatalf("list forum topics: %v", err)
	}
	for _, topic := range topics.Topics {
		if topic.TopicID == topicA.Topic.TopicID && topic.UnreadReactionsCount != 0 {
			t.Fatalf("topic A reaction count = %d, want 0 (General reply reaction misattributed)", topic.UnreadReactionsCount)
		}
	}
}

func TestStoryStoreExistsIsReadOnlyForChannelStoryPostgres(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	owner, viewer := createStoryTestUsers(t, ctx, pool)
	channels := NewChannelStore(pool)
	created, err := channels.CreateChannel(ctx, domain.CreateChannelRequest{
		CreatorUserID: owner.ID, Title: "Story Exists " + randomSuffix(t), Broadcast: true,
		MemberUserIDs: []int64{viewer.ID}, Date: 1700003000,
	})
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	channelPeer := domain.Peer{Type: domain.PeerTypeChannel, ID: created.Channel.ID}
	t.Cleanup(func() {
		cleanupChannelStoryTestRows(t, context.Background(), pool, created.Channel.ID, []int64{owner.ID, viewer.ID})
	})
	store := NewStoryStore(pool)
	story, err := store.CreateStory(ctx, domain.StoryCreateRequest{
		Owner: channelPeer, RandomID: 1700003001, Date: 1700003001, Period: 86400, Public: true,
	})
	if err != nil {
		t.Fatalf("create channel story: %v", err)
	}
	exists, err := store.StoryExists(ctx, owner.ID, channelPeer, story.Story.ID)
	if err != nil || !exists {
		t.Fatalf("StoryExists owner/channel story = %v/%v, want true", exists, err)
	}
	viewerIDs, err := store.ListStoryViewerIDs(ctx, channelPeer, story.Story.ID, 10)
	if err != nil {
		t.Fatalf("list story viewer ids: %v", err)
	}
	if len(viewerIDs) != 0 {
		t.Fatalf("story viewer ids after read-only exists = %v, want none", viewerIDs)
	}
}

func TestStoryStoreListAlbumsFiltersPrivateStoriesPostgres(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	owner, viewer := createStoryTestUsers(t, ctx, pool)
	store := NewStoryStore(pool)
	ownerPeer := domain.Peer{Type: domain.PeerTypeUser, ID: owner.ID}
	privatePhoto := &domain.Photo{ID: 9711, AccessHash: 111, DCID: 2, Sizes: []domain.PhotoSize{{Kind: domain.PhotoSizeKindDefault, Type: "m", W: 100, H: 100, Size: 10}}}
	publicPhoto := &domain.Photo{ID: 9712, AccessHash: 112, DCID: 2, Sizes: []domain.PhotoSize{{Kind: domain.PhotoSizeKindDefault, Type: "m", W: 100, H: 100, Size: 10}}}
	for _, story := range []domain.Story{
		{
			Owner: ownerPeer, ID: 1, Date: 1700002000, ExpireDate: 2_000_000_000, CloseFriends: true,
			Media: &domain.MessageMedia{Kind: domain.MessageMediaKindPhoto, Photo: privatePhoto},
		},
		{
			Owner: ownerPeer, ID: 2, Date: 1700002001, ExpireDate: 2_000_000_000, Public: true,
			Media: &domain.MessageMedia{Kind: domain.MessageMediaKindPhoto, Photo: publicPhoto},
		},
	} {
		if _, err := store.UpsertStory(ctx, domain.UpsertStoryRequest{Story: story}); err != nil {
			t.Fatalf("upsert story %d: %v", story.ID, err)
		}
	}
	if _, err := store.CreateStoryAlbum(ctx, domain.StoryAlbumCreateRequest{
		Owner: ownerPeer, Title: "Mixed", Stories: []int{1, 2},
	}); err != nil {
		t.Fatalf("create album: %v", err)
	}
	albums, err := store.ListStoryAlbums(ctx, viewer.ID, ownerPeer)
	if err != nil || len(albums) != 1 {
		t.Fatalf("viewer albums = %+v err=%v, want 1", albums, err)
	}
	if len(albums[0].StoryIDs) != 1 || albums[0].StoryIDs[0] != 2 || albums[0].IconPhoto == nil || albums[0].IconPhoto.ID != publicPhoto.ID {
		t.Fatalf("viewer album = %+v, want only public story 2 with its icon", albums[0])
	}
}

func TestStoryStoreAlbumMutationsFilterAndRejectExpiredStoriesPostgres(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	owner, _ := createStoryTestUsers(t, ctx, pool)
	store := NewStoryStore(pool)
	ownerPeer := domain.Peer{Type: domain.PeerTypeUser, ID: owner.ID}
	photo1 := &domain.Photo{ID: 9721, AccessHash: 121, DCID: 2, Sizes: []domain.PhotoSize{{Kind: domain.PhotoSizeKindDefault, Type: "m", W: 100, H: 100, Size: 10}}}
	photo2 := &domain.Photo{ID: 9722, AccessHash: 122, DCID: 2, Sizes: []domain.PhotoSize{{Kind: domain.PhotoSizeKindDefault, Type: "m", W: 100, H: 100, Size: 10}}}
	for _, story := range []domain.Story{
		{Owner: ownerPeer, ID: 1, Date: 1_700_000_000, ExpireDate: 1_800_000_000, Public: true, Media: &domain.MessageMedia{Kind: domain.MessageMediaKindPhoto, Photo: photo1}},
		{Owner: ownerPeer, ID: 2, Date: 1_700_000_001, ExpireDate: 1_700_000_100, Public: true, Media: &domain.MessageMedia{Kind: domain.MessageMediaKindPhoto, Photo: photo2}},
		{Owner: ownerPeer, ID: 3, Date: 1_700_000_002, ExpireDate: 1_700_000_100, Public: true, Media: &domain.MessageMedia{Kind: domain.MessageMediaKindPhoto, Photo: photo2}},
	} {
		if _, err := store.UpsertStory(ctx, domain.UpsertStoryRequest{Story: story}); err != nil {
			t.Fatalf("upsert story %d: %v", story.ID, err)
		}
	}
	if _, err := store.CreateStoryAlbum(ctx, domain.StoryAlbumCreateRequest{
		Owner: ownerPeer, Title: "Expired", Stories: []int{3}, Now: 1_700_000_200,
	}); !errors.Is(err, domain.ErrStoryNotFound) {
		t.Fatalf("create album with expired story err = %v, want ErrStoryNotFound", err)
	}
	album, err := store.CreateStoryAlbum(ctx, domain.StoryAlbumCreateRequest{
		Owner: ownerPeer, Title: "Mixed", Stories: []int{1, 2}, Now: 1_700_000_000,
	})
	if err != nil || len(album.StoryIDs) != 2 {
		t.Fatalf("create mixed album = %+v err=%v", album, err)
	}
	updated, err := store.UpdateStoryAlbum(ctx, domain.StoryAlbumUpdateRequest{
		Owner: ownerPeer, ID: album.ID, UpdateTitle: true, Title: "Later", Now: 1_700_000_200,
	})
	if err != nil {
		t.Fatalf("update album after expiry: %v", err)
	}
	if len(updated.StoryIDs) != 1 || updated.StoryIDs[0] != 1 || updated.IconPhoto == nil || updated.IconPhoto.ID != photo1.ID {
		t.Fatalf("updated album after expiry = %+v, want only active story 1 and icon %d", updated, photo1.ID)
	}
	if _, err := store.UpdateStoryAlbum(ctx, domain.StoryAlbumUpdateRequest{
		Owner: ownerPeer, ID: album.ID, AddStories: []int{3}, Now: 1_700_000_200,
	}); !errors.Is(err, domain.ErrStoryNotFound) {
		t.Fatalf("add expired story err = %v, want ErrStoryNotFound", err)
	}
}

func TestPasswordStoreMutateAccountSettingsPostgres(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	users := NewUserStore(pool)
	user, err := users.Create(ctx, domain.User{AccessHash: 7801, Phone: "+1772" + randomSuffix(t) + "04", FirstName: "MutateSettings"})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM account_settings WHERE user_id = $1`, user.ID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM users WHERE id = $1`, user.ID)
	})
	store := NewPasswordStore(pool)
	out, changed, err := store.MutateAccountSettings(ctx, user.ID, func(current domain.AccountSettings) (domain.AccountSettings, bool, error) {
		if current.AccountTTLDays != domain.DefaultAccountTTLDays || current.AuthorizationTTLDays != 180 {
			t.Fatalf("initial defaults = %+v", current)
		}
		current.SensitiveContentEnabled = true
		current.AuthorizationTTLDays = 45
		current.AutoDownload.Low = domain.AutoDownloadPreset{PhotoSizeMax: 12345}
		return current, true, nil
	})
	if err != nil || !changed || !out.SensitiveContentEnabled || out.AuthorizationTTLDays != 45 {
		t.Fatalf("first mutation = %+v changed=%v err=%v", out, changed, err)
	}
	out, changed, err = store.MutateAccountSettings(ctx, user.ID, func(current domain.AccountSettings) (domain.AccountSettings, bool, error) {
		if !current.SensitiveContentEnabled || current.AuthorizationTTLDays != 45 || current.AutoDownload.Low.PhotoSizeMax != 12345 {
			t.Fatalf("second mutation lost fields: %+v", current)
		}
		current.AutoSave.Users = domain.AutoSaveSettings{Photos: true, VideoMaxSize: 2048}
		current.ContactSignUpSilent = true
		return current, true, nil
	})
	if err != nil || !changed || !out.AutoSave.Users.Photos || out.AutoSave.Users.VideoMaxSize != 2048 || !out.ContactSignUpSilent {
		t.Fatalf("second mutation = %+v changed=%v err=%v", out, changed, err)
	}
	if _, changed, err := store.MutateAccountSettings(ctx, user.ID, func(current domain.AccountSettings) (domain.AccountSettings, bool, error) {
		return current, false, nil
	}); err != nil || changed {
		t.Fatalf("no-op mutation changed=%v err=%v, want false,nil", changed, err)
	}
	got, found, err := store.GetAccountSettings(ctx, user.ID)
	if err != nil || !found || !got.SensitiveContentEnabled || got.AuthorizationTTLDays != 45 || !got.AutoSave.Users.Photos || !got.ContactSignUpSilent {
		t.Fatalf("stored settings = %+v found=%v err=%v", got, found, err)
	}
}

func TestDonationStoreIgnoreDepositPostgres(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	store := NewDonationStore(pool)
	txHash := "0xignore" + randomSuffix(t)
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM donation_deposits WHERE chain_key = 'sepolia' AND tx_hash = $1`, txHash)
	})
	deposit, created, err := store.RecordDonationDeposit(ctx, domain.DonationDeposit{
		UserID: 424246, ChainKey: "sepolia", TxHash: txHash, LogIndex: -1,
		BlockNumber: 10, AmountRaw: "1", Status: domain.DonationDepositPending,
	})
	if err != nil || !created {
		t.Fatalf("record deposit = %+v created=%v err=%v", deposit, created, err)
	}
	if _, err := store.UpdateDonationDepositConfirmations(ctx, "sepolia", txHash, "", -1, 10); err != nil {
		t.Fatalf("confirm deposit: %v", err)
	}
	ignored, err := store.IgnoreDonationDeposit(ctx, deposit.ID)
	if err != nil || !ignored {
		t.Fatalf("ignore deposit = %v err=%v, want true", ignored, err)
	}
	if again, err := store.IgnoreDonationDeposit(ctx, deposit.ID); err != nil || again {
		t.Fatalf("ignore deposit again = %v err=%v, want false", again, err)
	}
	if _, credited, err := store.CreditDonationDeposit(ctx, deposit.ID, 1, 1, 1); err != nil || credited {
		t.Fatalf("credit ignored deposit credited=%v err=%v, want false", credited, err)
	}
	var status string
	if err := pool.QueryRow(ctx, `SELECT status FROM donation_deposits WHERE id = $1`, deposit.ID).Scan(&status); err != nil || status != string(domain.DonationDepositIgnored) {
		t.Fatalf("deposit status = %q err=%v, want ignored", status, err)
	}
}
