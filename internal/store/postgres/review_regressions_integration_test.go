package postgres

import (
	"context"
	"crypto/sha256"
	"fmt"
	"testing"
	"time"

	"telesrv/internal/domain"
)

func TestMediaStoreGetDocumentByHashPostgres(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	store := NewMediaStore(pool)
	docID := int64(9_100_000_000_000_000_500 + int64(len(randomSuffix(t))))
	blob := postgresTestBlob(fmt.Sprintf("doc:%d", docID), "document-by-hash-"+randomSuffix(t), 321, "image/jpeg")
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM file_blobs WHERE location_key = $1`, blob.LocationKey)
		_, _ = pool.Exec(context.Background(), `DELETE FROM documents WHERE id = $1`, docID)
	})
	if err := store.PutFileBlob(ctx, blob); err != nil {
		t.Fatalf("put blob: %v", err)
	}
	doc := domain.Document{
		ID: docID, AccessHash: 501, DCID: 2, MimeType: "image/jpeg", Size: 321, Date: 1700000000,
		Attributes: []domain.DocumentAttribute{{Kind: domain.DocAttrImageSize, W: 10, H: 10}},
	}
	if err := store.PutDocument(ctx, doc); err != nil {
		t.Fatalf("put document: %v", err)
	}
	got, found, err := store.GetDocumentByHash(ctx, blob.SHA256, blob.Size, blob.MimeType)
	if err != nil || !found || got.ID != docID || len(got.Attributes) != 1 {
		t.Fatalf("GetDocumentByHash = %+v found=%v err=%v, want document %d", got, found, err, docID)
	}
	wrong := make([]byte, sha256.Size)
	wrong[0] = 0x7f
	if _, found, err := store.GetDocumentByHash(ctx, wrong, blob.Size, blob.MimeType); err != nil || found {
		t.Fatalf("GetDocumentByHash wrong digest = found:%v err:%v, want not found", found, err)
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
	if err := store.MarkTranscriptionDone(ctx, docID, "hello"); err != nil {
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
	if err := purgeDeletedBotPrivateState(ctx, tx, user.ID, time.Now().UTC()); err != nil {
		t.Fatalf("purgeDeletedBotPrivateState: %v", err)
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
			Owner: ownerPeer, ID: 1, Date: 1700002000, ExpireDate: 1700087400, CloseFriends: true,
			Media: &domain.MessageMedia{Kind: domain.MessageMediaKindPhoto, Photo: privatePhoto},
		},
		{
			Owner: ownerPeer, ID: 2, Date: 1700002001, ExpireDate: 1700087400, Public: true,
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
