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
	if got := channelMentionTopID(generalReply); got != 0 {
		t.Fatalf("General reply mention top id = %d, want 0 (not reply_to_msg_id)", got)
	}
}

func TestForumGeneralReplyMentionAndMediaSearch(t *testing.T) {
	ctx := context.Background()
	store := NewChannelStore()
	const owner, member = int64(801), int64(802)
	created, err := store.CreateChannel(ctx, domain.CreateChannelRequest{
		CreatorUserID: owner, Title: "General replies", Megagroup: true, Forum: true,
		MemberUserIDs: []int64{member}, Date: 1000,
	})
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	channelID := created.Channel.ID
	if _, err := store.CreateForumTopic(ctx, domain.CreateChannelForumTopicRequest{
		UserID: owner, ChannelID: channelID, RandomID: 11, Title: "Topic A", Date: 1001,
	}); err != nil {
		t.Fatalf("create topic: %v", err)
	}
	channelPeer := domain.Peer{Type: domain.PeerTypeChannel, ID: channelID}
	root, err := store.SendChannelMessage(ctx, domain.SendChannelMessageRequest{
		UserID: member, ChannelID: channelID, RandomID: 20, Message: "general root", Date: 1002,
	})
	if err != nil {
		t.Fatalf("send general root: %v", err)
	}
	reply, err := store.SendChannelMessage(ctx, domain.SendChannelMessageRequest{
		UserID: owner, ChannelID: channelID, RandomID: 21, Message: "general reply", Date: 1003,
		ReplyTo: &domain.MessageReply{MessageID: root.Message.ID, Peer: channelPeer},
		Media: &domain.MessageMedia{
			Kind:  domain.MessageMediaKindPhoto,
			Photo: &domain.Photo{ID: 77, AccessHash: 7},
		},
	})
	if err != nil {
		t.Fatalf("send general reply: %v", err)
	}
	if reply.Message.ReplyTo == nil || reply.Message.ReplyTo.TopMessageID != 0 || reply.Message.ReplyTo.ForumTopic {
		t.Fatalf("General reply placement = %+v, want topic-less General reply", reply.Message.ReplyTo)
	}
	mentions, err := store.ListChannelUnreadMentions(ctx, member, domain.ChannelUnreadMentionsFilter{
		ChannelID: channelID, TopMsgID: domain.ForumGeneralTopicID, Limit: 10,
	})
	if err != nil {
		t.Fatalf("list general mentions: %v", err)
	}
	if mentions.Count != 1 || len(mentions.Messages) != 1 || mentions.Messages[0].ID != reply.Message.ID {
		t.Fatalf("General mentions = count %d messages %+v, want reply %d", mentions.Count, mentions.Messages, reply.Message.ID)
	}
	history, err := store.ListChannelHistory(ctx, member, domain.ChannelHistoryFilter{
		ChannelID: channelID, TopMsgID: domain.ForumGeneralTopicID, Limit: 20,
	})
	if err != nil {
		t.Fatalf("list general history: %v", err)
	}
	foundReply := false
	for _, msg := range history.Messages {
		if msg.ID == reply.Message.ID {
			foundReply = true
		}
	}
	if !foundReply {
		t.Fatalf("General history = %+v, missing reply %d", history.Messages, reply.Message.ID)
	}
	media, err := store.SearchChannelMedia(ctx, member, channelID, domain.MediaSearchRequest{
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
}

func TestUnreadPollVoteStoresReportReadinessOnlyWithPollAuthority(t *testing.T) {
	messages := NewMessageStore()
	if messages.UnreadPollVotesReady() {
		t.Fatal("memory MessageStore reported unread-poll readiness without poll authority")
	}
	if (*MessageStore)(nil).UnreadPollVotesReady() {
		t.Fatal("nil MessageStore reported unread-poll readiness")
	}
	polls := NewPollStore()
	messages.AttachPollStore(polls)
	if !messages.UnreadPollVotesReady() {
		t.Fatal("memory MessageStore not ready after AttachPollStore")
	}

	channels := NewChannelStore()
	if channels.UnreadPollVotesReady() {
		t.Fatal("memory ChannelStore reported unread-poll readiness without poll authority")
	}
	if (*ChannelStore)(nil).UnreadPollVotesReady() {
		t.Fatal("nil ChannelStore reported unread-poll readiness")
	}
	channels.AttachPollStore(polls)
	if !channels.UnreadPollVotesReady() {
		t.Fatal("memory ChannelStore not ready after AttachPollStore")
	}
}

func TestUnreadPollVoteQueriesFindPollsBeyondHistoryWindow(t *testing.T) {
	ctx := context.Background()
	polls := NewPollStore()
	const owner, friend, channelOwner, channelMember = int64(2001), int64(2002), int64(3001), int64(3002)
	privatePollID, channelPollID := int64(9001), int64(9002)
	options := [][]byte{[]byte("a"), []byte("b")}
	answers := []domain.MessagePollAnswer{{Option: []byte("a"), Text: "A"}, {Option: []byte("b"), Text: "B"}}
	for _, def := range []domain.PollDefinition{
		{ID: privatePollID, CreatorUserID: owner, Options: options, Answers: answers},
		{ID: channelPollID, CreatorUserID: channelOwner, Options: options, Answers: answers},
	} {
		if err := polls.CreatePoll(ctx, def); err != nil {
			t.Fatalf("create poll %d: %v", def.ID, err)
		}
	}
	if err := polls.Vote(privatePollID, friend, [][]byte{[]byte("a")}, 50); err != nil {
		t.Fatalf("vote private poll: %v", err)
	}
	if err := polls.Vote(channelPollID, channelMember, [][]byte{[]byte("a")}, 50); err != nil {
		t.Fatalf("vote channel poll: %v", err)
	}

	// Private: poll message id 1 is older than 2100 newer noise messages.
	messages := NewMessageStore()
	messages.AttachPollStore(polls)
	peer := domain.Peer{Type: domain.PeerTypeUser, ID: friend}
	rows := make([]domain.Message, 0, 2101)
	rows = append(rows, domain.Message{
		ID: 1, OwnerUserID: owner, Peer: peer, From: domain.Peer{Type: domain.PeerTypeUser, ID: owner}, Date: 1000,
		Media: &domain.MessageMedia{Kind: domain.MessageMediaKindPoll, Poll: &domain.MessagePoll{ID: privatePollID, Answers: answers}},
	})
	for id := 2; id <= 2101; id++ {
		rows = append(rows, domain.Message{
			ID: id, OwnerUserID: owner, Peer: peer, From: domain.Peer{Type: domain.PeerTypeUser, ID: owner},
			Date: 1000 + id, Body: "noise",
		})
	}
	messages.m[owner] = rows
	privateList, err := messages.ListUnreadPollVoteMessages(ctx, owner, domain.UnreadPollVotesFilter{Peer: peer, Limit: 10})
	if err != nil {
		t.Fatalf("list private unread polls: %v", err)
	}
	if privateList.Count != 1 || len(privateList.Messages) != 1 || privateList.Messages[0].ID != 1 {
		t.Fatalf("private unread polls = count %d messages %+v, want poll message 1", privateList.Count, privateList.Messages)
	}

	// Channel: same shape over channel messages.
	channels := NewChannelStore()
	channels.AttachPollStore(polls)
	created, err := channels.CreateChannel(ctx, domain.CreateChannelRequest{
		CreatorUserID: channelOwner, Title: "polls", Megagroup: true,
		MemberUserIDs: []int64{channelMember}, Date: 1000,
	})
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	channelID := created.Channel.ID
	channelRows := make([]domain.ChannelMessage, 0, 2101)
	channelRows = append(channelRows, domain.ChannelMessage{
		ChannelID: channelID, ID: 1, SenderUserID: channelOwner,
		From: domain.Peer{Type: domain.PeerTypeChannel, ID: channelID}, Date: 1000,
		Media: &domain.MessageMedia{Kind: domain.MessageMediaKindPoll, Poll: &domain.MessagePoll{ID: channelPollID, Answers: answers}},
	})
	for id := 2; id <= 2101; id++ {
		channelRows = append(channelRows, domain.ChannelMessage{
			ChannelID: channelID, ID: id, SenderUserID: channelMember,
			From: domain.Peer{Type: domain.PeerTypeUser, ID: channelMember}, Date: 1000 + id, Body: "noise",
		})
	}
	channels.mu.Lock()
	channels.messages[channelID] = channelRows
	channels.mu.Unlock()
	channelList, err := channels.ListChannelUnreadPollVoteMessages(ctx, channelOwner, domain.UnreadPollVotesFilter{
		Peer: domain.Peer{Type: domain.PeerTypeChannel, ID: channelID}, Limit: 10,
	})
	if err != nil {
		t.Fatalf("list channel unread polls: %v", err)
	}
	if channelList.Count != 1 || len(channelList.Messages) != 1 || channelList.Messages[0].ID != 1 {
		t.Fatalf("channel unread polls = count %d messages %+v, want poll message 1", channelList.Count, channelList.Messages)
	}
}

func TestPrivateUnreadPollVoteForwardPaginationSkipsGap(t *testing.T) {
	ctx := context.Background()
	polls := NewPollStore()
	const owner, friend = int64(2011), int64(2012)
	const pollID = int64(9011)
	options := [][]byte{[]byte("a"), []byte("b")}
	answers := []domain.MessagePollAnswer{{Option: []byte("a"), Text: "A"}, {Option: []byte("b"), Text: "B"}}
	if err := polls.CreatePoll(ctx, domain.PollDefinition{ID: pollID, CreatorUserID: owner, Options: options, Answers: answers}); err != nil {
		t.Fatalf("create poll: %v", err)
	}
	if err := polls.Vote(pollID, friend, [][]byte{[]byte("a")}, 50); err != nil {
		t.Fatalf("vote: %v", err)
	}
	messages := NewMessageStore()
	messages.AttachPollStore(polls)
	peer := domain.Peer{Type: domain.PeerTypeUser, ID: friend}
	rows := make([]domain.Message, 0, 8)
	for id := 1; id <= 8; id++ {
		rows = append(rows, domain.Message{
			ID: id, OwnerUserID: owner, Peer: peer, From: domain.Peer{Type: domain.PeerTypeUser, ID: owner}, Date: 1000 + id,
			Media: &domain.MessageMedia{Kind: domain.MessageMediaKindPoll, Poll: &domain.MessagePoll{ID: pollID, Answers: answers}},
		})
	}
	messages.m[owner] = rows
	// Matched ids [8..1]; forward from offset_id=3 selects [3..8], then
	// add_offset=-4 with limit=2 skips -add_offset-limit=2 rows ([3,4]) and
	// returns [6,5] newest-first.
	list, err := messages.ListUnreadPollVoteMessages(ctx, owner, domain.UnreadPollVotesFilter{
		Peer: peer, OffsetID: 3, AddOffset: -4, Limit: 2,
	})
	if err != nil {
		t.Fatalf("list private unread polls: %v", err)
	}
	if len(list.Messages) != 2 || list.Messages[0].ID != 6 || list.Messages[1].ID != 5 {
		t.Fatalf("forward page = %+v, want ids [6 5]", list.Messages)
	}
	if list.Count != 8 {
		t.Fatalf("forward page count = %d, want 8", list.Count)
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
			Owner: owner, ID: 1, Date: 100, ExpireDate: 2_000_000_000, CloseFriends: true,
			Media: &domain.MessageMedia{Kind: domain.MessageMediaKindPhoto, Photo: privatePhoto},
		},
		{
			Owner: owner, ID: 2, Date: 101, ExpireDate: 2_000_000_000, Public: true,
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

func TestMemoryTranscriptionStoreFeedbackRoundTrip(t *testing.T) {
	ctx := context.Background()
	store := NewMessageTranscriptionStore()
	row, created, err := store.CreateTranscriptionPending(ctx, domain.PendingTranscriptionRequest{
		DocumentID: 55, TranscriptionID: 77, RequestedBy: 1001,
		Peer: domain.Peer{Type: domain.PeerTypeUser, ID: 1002}, MsgID: 7,
	})
	if err != nil || !created || row.Status != domain.TranscriptionStatusPending {
		t.Fatalf("create transcription = %+v created=%v err=%v", row, created, err)
	}
	if err := store.MarkTranscriptionDone(ctx, 55, "hello", nil); err != nil {
		t.Fatalf("mark done: %v", err)
	}
	if found, err := store.RateTranscription(ctx, 77, true); err != nil || !found {
		t.Fatalf("rate transcription found=%v err=%v, want true,nil", found, err)
	}
	got, found, err := store.GetTranscription(ctx, 55)
	if err != nil || !found || got.FeedbackGood == nil || !*got.FeedbackGood {
		t.Fatalf("transcription after rate = %+v found=%v err=%v, want feedback true", got, found, err)
	}
	if found, err := store.RateTranscription(ctx, 78, true); err != nil || found {
		t.Fatalf("missing transcription rate found=%v err=%v, want false,nil", found, err)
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
