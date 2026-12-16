package memory

import (
	"context"
	"errors"
	"testing"

	"telesrv/internal/domain"
)

func TestChannelHistoryGeneralTopicIncludesReplies(t *testing.T) {
	generalReply := domain.ChannelMessage{ID: 10, ReplyTo: &domain.MessageReply{MessageID: 7}}
	if !channelMessageMatchesTopic(generalReply, domain.ForumGeneralTopicID) {
		t.Fatal("General topic must include a reply whose reply_to_msg_id is non-zero and top is unset")
	}
	explicitGeneral := domain.ChannelMessage{ID: 11, ReplyTo: &domain.MessageReply{MessageID: 7, TopMessageID: 1}}
	if !channelMessageMatchesTopic(explicitGeneral, domain.ForumGeneralTopicID) {
		t.Fatal("General topic must include reply_to_top_id=1")
	}
	otherTopic := domain.ChannelMessage{ID: 12, ReplyTo: &domain.MessageReply{MessageID: 7, TopMessageID: 2}}
	if channelMessageMatchesTopic(otherTopic, domain.ForumGeneralTopicID) {
		t.Fatal("General topic leaked a reply placed in topic 2")
	}
	if !channelMessageMatchesTopic(otherTopic, 2) {
		t.Fatal("topic 2 must include its own reply")
	}
}

func TestRemovePollOptionKeepsMinimumAnswersAndApplyPollStateClearsAnswers(t *testing.T) {
	ctx := context.Background()
	store := NewPollStore()
	def := domain.PollDefinition{
		ID: 501, CreatorUserID: 7,
		Options:     [][]byte{[]byte("a"), []byte("b")},
		Answers:     []domain.MessagePollAnswer{{Option: []byte("a"), Text: "A"}, {Option: []byte("b"), Text: "B"}},
		OpenAnswers: true,
	}
	if err := store.CreatePoll(ctx, def); err != nil {
		t.Fatalf("create poll: %v", err)
	}
	if _, err := store.RemovePollOption(ctx, def.ID, []byte("b"), 500); !errors.Is(err, domain.ErrPollOptionInvalid) {
		t.Fatalf("remove below minimum err = %v, want ErrPollOptionInvalid", err)
	}
	got, found, err := store.GetPollDefinition(ctx, def.ID)
	if err != nil || !found || len(got.Options) != 2 {
		t.Fatalf("poll after rejected removal = %+v found=%v err=%v, want 2 options", got, found, err)
	}

	poll := domain.MessagePoll{Answers: []domain.MessagePollAnswer{{Option: []byte("a"), Text: "A"}}}
	domain.ApplyPollState(&poll, domain.PollDefinition{ID: def.ID}, domain.MessagePollResults{}, 100)
	if len(poll.Answers) != 0 {
		t.Fatalf("ApplyPollState with no options left answers = %+v, want cleared", poll.Answers)
	}
}

func TestListInviteImportersSearchUsesAttachedUsers(t *testing.T) {
	ctx := context.Background()
	users := NewUserStore()
	owner, err := users.Create(ctx, domain.User{AccessHash: 1, Phone: "15550000001", FirstName: "Owner"})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	target, err := users.Create(ctx, domain.User{AccessHash: 2, Phone: "15550000002", FirstName: "Searchable", LastName: "Person", Username: "searchable_person"})
	if err != nil {
		t.Fatalf("create target: %v", err)
	}
	channels := NewChannelStore(users)
	created, err := channels.CreateChannel(ctx, domain.CreateChannelRequest{
		CreatorUserID: owner.ID, Title: "Importers", Megagroup: true, Date: 1000,
	})
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	channelID := created.Channel.ID
	channels.importers[channelID] = map[int64]domain.ChannelInviteImporter{
		target.ID: {ChannelID: channelID, InviteID: 1, UserID: target.ID, Date: 1100},
	}
	list, err := channels.ListInviteImporters(ctx, domain.ChannelInviteImportersRequest{
		UserID: owner.ID, ChannelID: channelID, Query: "searchable", Limit: 10,
	})
	if err != nil {
		t.Fatalf("ListInviteImporters query: %v", err)
	}
	if list.Count != 1 || len(list.Importers) != 1 || list.Importers[0].UserID != target.ID {
		t.Fatalf("searched importers = %+v, want target %d", list, target.ID)
	}
}

func TestListStoryAlbumsFiltersPrivateStoriesAndIcons(t *testing.T) {
	ctx := context.Background()
	store := NewStoryStore()
	owner := domain.Peer{Type: domain.PeerTypeUser, ID: 1001}
	viewerID := int64(2001)
	privatePhoto := &domain.Photo{ID: 55, AccessHash: 5, Sizes: []domain.PhotoSize{{Kind: domain.PhotoSizeKindDefault, Type: "m", W: 100, H: 100, Size: 10}}}
	publicPhoto := &domain.Photo{ID: 66, AccessHash: 6, Sizes: []domain.PhotoSize{{Kind: domain.PhotoSizeKindDefault, Type: "m", W: 100, H: 100, Size: 10}}}
	for _, story := range []domain.Story{
		{
			Owner: owner, ID: 1, Date: 100, ExpireDate: 1000, CloseFriends: true,
			Media: &domain.MessageMedia{Kind: domain.MessageMediaKindPhoto, Photo: privatePhoto},
		},
		{
			Owner: owner, ID: 2, Date: 101, ExpireDate: 1000, Public: true,
			Media: &domain.MessageMedia{Kind: domain.MessageMediaKindPhoto, Photo: publicPhoto},
		},
	} {
		if _, err := store.UpsertStory(ctx, domain.UpsertStoryRequest{Story: story}); err != nil {
			t.Fatalf("upsert story %d: %v", story.ID, err)
		}
	}
	if _, err := store.CreateStoryAlbum(ctx, domain.StoryAlbumCreateRequest{
		Owner: owner, Title: "Mixed", Stories: []int{1, 2},
	}); err != nil {
		t.Fatalf("create album: %v", err)
	}
	albums, err := store.ListStoryAlbums(ctx, viewerID, owner)
	if err != nil {
		t.Fatalf("list albums viewer: %v", err)
	}
	if len(albums) != 1 {
		t.Fatalf("viewer albums = %+v, want 1", albums)
	}
	if len(albums[0].StoryIDs) != 1 || albums[0].StoryIDs[0] != 2 {
		t.Fatalf("viewer album story ids = %v, want only public story 2", albums[0].StoryIDs)
	}
	if albums[0].IconPhoto == nil || albums[0].IconPhoto.ID != publicPhoto.ID {
		t.Fatalf("viewer album icon = %+v, want public story photo %d", albums[0].IconPhoto, publicPhoto.ID)
	}
	albums, err = store.ListStoryAlbums(ctx, owner.ID, owner)
	if err != nil {
		t.Fatalf("list albums owner: %v", err)
	}
	if len(albums) != 1 || len(albums[0].StoryIDs) != 2 || albums[0].IconPhoto == nil || albums[0].IconPhoto.ID != privatePhoto.ID {
		t.Fatalf("owner albums = %+v, want both stories and private icon", albums)
	}
}

func TestMemoryAccountSettingsClonesAutoSaveExceptions(t *testing.T) {
	ctx := context.Background()
	store := NewPasswordStore()
	settings := domain.AccountSettings{AutoSave: domain.AutoSaveSettingsSet{
		Exceptions: []domain.AutoSaveException{{
			Peer:     domain.Peer{Type: domain.PeerTypeUser, ID: 7},
			Settings: domain.AutoSaveSettings{Photos: true},
		}},
	}}
	if err := store.SaveAccountSettings(ctx, 1001, settings); err != nil {
		t.Fatalf("save account settings: %v", err)
	}
	got, found, err := store.GetAccountSettings(ctx, 1001)
	if err != nil || !found {
		t.Fatalf("get account settings found=%v err=%v", found, err)
	}
	got.AutoSave.Exceptions[0].Settings.Photos = false
	again, found, err := store.GetAccountSettings(ctx, 1001)
	if err != nil || !found || !again.AutoSave.Exceptions[0].Settings.Photos {
		t.Fatalf("stored settings mutated through shared slice: %+v found=%v err=%v", again, found, err)
	}
	batch, err := store.GetAccountSettingsBatch(ctx, []int64{1001})
	if err != nil {
		t.Fatalf("get batch: %v", err)
	}
	batch[1001].AutoSave.Exceptions[0].Settings.Photos = false
	again, _, _ = store.GetAccountSettings(ctx, 1001)
	if !again.AutoSave.Exceptions[0].Settings.Photos {
		t.Fatal("batch result mutated stored exceptions slice")
	}
}

func TestRefreshChannelStatsRollupsInvalidChannelLeavesNoLease(t *testing.T) {
	ctx := context.Background()
	channels := NewChannelStore()
	_, err := channels.RefreshChannelStatsRollups(ctx, domain.ChannelStatsRollupRefreshRequest{
		ChannelID: 999999,
		Period:    domain.StatsPeriod{MinDate: 1_700_006_400, MaxDate: 1_700_006_400 + 86400},
		Owner:     "worker-a",
		LeaseTTL:  60,
		Now:       1_700_010_000,
	})
	if !errors.Is(err, domain.ErrChannelInvalid) {
		t.Fatalf("invalid channel refresh err = %v, want ErrChannelInvalid", err)
	}
	if len(channels.statsRollupLeases) != 0 {
		t.Fatalf("invalid channel left leases = %+v, want none", channels.statsRollupLeases)
	}
}
