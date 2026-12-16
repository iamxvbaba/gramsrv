package memory

import (
	"context"
	"testing"

	"telesrv/internal/domain"
)

func TestChannelHistoryFilterTopMsgIDScopesForumTopic(t *testing.T) {
	ctx := context.Background()
	store := NewChannelStore()
	const owner int64 = 701
	const other int64 = 702
	created, err := store.CreateChannel(ctx, domain.CreateChannelRequest{
		CreatorUserID: owner, Title: "Topic history", Megagroup: true, Forum: true,
		MemberUserIDs: []int64{other}, Date: 1000,
	})
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	channelID := created.Channel.ID

	topicIDs := make([]int, 0, 2)
	for i := 0; i < 2; i++ {
		topicRes, err := store.CreateForumTopic(ctx, domain.CreateChannelForumTopicRequest{
			UserID: owner, ChannelID: channelID, RandomID: int64(10 + i),
			Title: "Topic", Date: 1100 + i,
		})
		if err != nil {
			t.Fatalf("create topic %d: %v", i, err)
		}
		topicIDs = append(topicIDs, topicRes.Topic.TopicID)
	}
	msgByTopic := make(map[int]int, len(topicIDs))
	for i, topicID := range topicIDs {
		sent, err := store.SendChannelMessage(ctx, domain.SendChannelMessageRequest{
			UserID: owner, ChannelID: channelID, RandomID: int64(100 + i),
			Message: "topic message", Date: 1200 + i,
			ReplyTo: &domain.MessageReply{Peer: domain.Peer{Type: domain.PeerTypeChannel, ID: channelID}, TopMessageID: topicID, ForumTopic: true},
		})
		if err != nil {
			t.Fatalf("send topic message %d: %v", i, err)
		}
		msgByTopic[topicID] = sent.Message.ID
	}
	for _, topicID := range topicIDs {
		history, err := store.ListChannelHistory(ctx, owner, domain.ChannelHistoryFilter{
			ChannelID: channelID,
			TopMsgID:  topicID,
			Limit:     20,
		})
		if err != nil {
			t.Fatalf("get topic %d history: %v", topicID, err)
		}
		wantID := msgByTopic[topicID]
		foundWanted := false
		for _, msg := range history.Messages {
			if msg.ID == wantID {
				foundWanted = true
			}
			if msg.ReplyTo != nil && msg.ReplyTo.TopMessageID != 0 &&
				msg.ReplyTo.TopMessageID != topicID && msg.ID != msg.ReplyTo.TopMessageID {
				t.Fatalf("topic %d history leaked message %d from topic %d", topicID, msg.ID, msg.ReplyTo.TopMessageID)
			}
		}
		if !foundWanted {
			t.Fatalf("topic %d history missing message %d: %+v", topicID, wantID, history.Messages)
		}
	}
}
