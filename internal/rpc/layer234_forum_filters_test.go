package rpc

import (
	"testing"

	"github.com/iamxvbaba/td/tg"

	"telesrv/internal/domain"
)

// createdForumTopicID extracts the root service message id of the topic just
// created by messages.createForumTopic.
func createdForumTopicID(t *testing.T, result tg.UpdatesClass, title string) int {
	t.Helper()
	updates, ok := result.(*tg.Updates)
	if !ok {
		t.Fatalf("create topic result = %T, want *tg.Updates", result)
	}
	for _, update := range updates.Updates {
		newMsg, ok := update.(*tg.UpdateNewChannelMessage)
		if !ok {
			continue
		}
		msg, ok := newMsg.Message.(*tg.MessageService)
		if !ok {
			continue
		}
		if action, ok := msg.Action.(*tg.MessageActionTopicCreate); ok && action.Title == title {
			return msg.ID
		}
	}
	t.Fatalf("create topic %q: no topicCreate service message in %+v", title, result)
	return 0
}

// Layer 234 adds the closed and icon_emoji_id filters to messages.getForumTopics.
// They must narrow the returned page (and its count) in the store, not just the
// RPC layer, so pagination stays consistent.
func TestLayer234GetForumTopicsClosedAndIconFilters(t *testing.T) {
	f := newRPCChannelFixture(t)
	owner := f.user(23401, "15550023401", "Owner")
	ctx := f.userCtx(owner)
	channel := createLayer233Megagroup(t, f, owner, "Layer234 Filters")
	if _, err := f.router.onChannelsToggleForum(ctx, &tg.ChannelsToggleForumRequest{
		Channel: inputChannel(channel), Enabled: true, Tabs: true,
	}); err != nil {
		t.Fatalf("toggle forum: %v", err)
	}
	peer := &tg.InputPeerChannel{ChannelID: channel.ID, AccessHash: channel.AccessHash}

	createTopic := func(title string, emoji int64, random int64) int {
		req := &tg.MessagesCreateForumTopicRequest{
			Peer: peer, Title: title, RandomID: random,
			IconColor: domain.DefaultForumTopicIconColor,
		}
		if emoji != 0 {
			req.SetIconEmojiID(emoji)
		}
		result, err := f.router.onMessagesCreateForumTopic(ctx, req)
		if err != nil {
			t.Fatalf("create topic %q: %v", title, err)
		}
		return createdForumTopicID(t, result, title)
	}

	emojiTopicID := createTopic("Emoji", 123456789, 234011)
	plainTopicID := createTopic("Plain", 0, 234012)
	// messages.editForumTopic reads the close flag, so set it explicitly.
	edit := &tg.MessagesEditForumTopicRequest{Peer: peer, TopicID: plainTopicID}
	edit.SetClosed(true)
	if _, err := f.router.onMessagesEditForumTopic(ctx, edit); err != nil {
		t.Fatalf("close topic: %v", err)
	}

	topicIDs := func(req *tg.MessagesGetForumTopicsRequest) map[int]struct{} {
		t.Helper()
		result, err := f.router.onMessagesGetForumTopics(ctx, req)
		if err != nil {
			t.Fatalf("getForumTopics: %v", err)
		}
		ids := make(map[int]struct{}, len(result.Topics))
		for _, item := range result.Topics {
			if topic, ok := item.(*tg.ForumTopic); ok {
				ids[topic.ID] = struct{}{}
			}
		}
		if result.Count != len(ids) {
			t.Fatalf("count = %d, want %d matching topics", result.Count, len(ids))
		}
		return ids
	}

	// The "General" topic (id 1) is synthesized and always included, so assert on
	// membership of the real topics rather than an exact page length.
	mustContain := func(name string, ids map[int]struct{}, want int) {
		t.Helper()
		if _, ok := ids[want]; !ok {
			t.Fatalf("%s ids = %v, want topic %d", name, ids, want)
		}
	}
	mustExclude := func(name string, ids map[int]struct{}, unwanted int) {
		t.Helper()
		if _, ok := ids[unwanted]; ok {
			t.Fatalf("%s ids = %v, must exclude topic %d", name, ids, unwanted)
		}
	}

	byIcon := &tg.MessagesGetForumTopicsRequest{Peer: peer, Limit: 10}
	byIcon.SetIconEmojiID(123456789)
	iconIDs := topicIDs(byIcon)
	mustContain("icon filter", iconIDs, emojiTopicID)
	mustExclude("icon filter", iconIDs, plainTopicID)

	closed := &tg.MessagesGetForumTopicsRequest{Peer: peer, Limit: 10}
	closed.SetClosed(true)
	closedIDs := topicIDs(closed)
	mustContain("closed filter", closedIDs, plainTopicID)
	mustExclude("closed filter", closedIDs, emojiTopicID)

	open := &tg.MessagesGetForumTopicsRequest{Peer: peer, Limit: 10}
	open.SetClosed(false)
	openIDs := topicIDs(open)
	mustContain("open filter", openIDs, emojiTopicID)
	mustExclude("open filter", openIDs, plainTopicID)
}
