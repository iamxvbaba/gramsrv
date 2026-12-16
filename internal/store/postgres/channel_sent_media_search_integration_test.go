package postgres

import (
	"context"
	"testing"

	"telesrv/internal/domain"
)

func TestChannelGlobalSearchSenderFilterPostgres(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	suffix := randomSuffix(t)
	users := NewUserStore(pool)
	owner, err := users.Create(ctx, domain.User{AccessHash: 7731, Phone: "+1893" + suffix + "01", FirstName: "SentOwner"})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	member, err := users.Create(ctx, domain.User{AccessHash: 7732, Phone: "+1893" + suffix + "02", FirstName: "SentMember"})
	if err != nil {
		t.Fatalf("create member: %v", err)
	}
	channels := NewChannelStore(pool)
	var channelID int64
	t.Cleanup(func() {
		if channelID != 0 {
			_, _ = pool.Exec(ctx, "DELETE FROM channels WHERE id = $1", channelID)
		}
		_, _ = pool.Exec(ctx, "DELETE FROM users WHERE id = ANY($1::bigint[])", []int64{owner.ID, member.ID})
	})
	created, err := channels.CreateChannel(ctx, domain.CreateChannelRequest{
		CreatorUserID: owner.ID, Title: "SentMedia " + suffix, Megagroup: true,
		MemberUserIDs: []int64{member.ID}, Date: 1700002200,
	})
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	channelID = created.Channel.ID
	photo := &domain.MessageMedia{Kind: domain.MessageMediaKindPhoto, Photo: &domain.Photo{ID: 21, AccessHash: 1}}
	ownerSent, err := channels.SendChannelMessage(ctx, domain.SendChannelMessageRequest{
		UserID: owner.ID, ChannelID: channelID, RandomID: 1, Message: "owner photo", Media: photo, Date: 1700002201,
	})
	if err != nil {
		t.Fatalf("send owner photo: %v", err)
	}
	memberSent, err := channels.SendChannelMessage(ctx, domain.SendChannelMessageRequest{
		UserID: member.ID, ChannelID: channelID, RandomID: 2, Message: "member photo", Media: photo, Date: 1700002202,
	})
	if err != nil {
		t.Fatalf("send member photo: %v", err)
	}
	search := func(sender int64) domain.ChannelHistory {
		h, err := channels.SearchJoinedMessages(ctx, owner.ID, domain.ChannelGlobalSearchRequest{
			SenderUserID: sender, MediaCategories: []domain.MediaCategory{domain.MediaCategoryPhoto}, Limit: 100,
		})
		if err != nil {
			t.Fatalf("search sender %d: %v", sender, err)
		}
		return h
	}
	asOwner := search(owner.ID)
	if asOwner.Count != 1 || len(asOwner.Messages) != 1 || asOwner.Messages[0].ID != ownerSent.Message.ID {
		t.Fatalf("owner sent media = %+v, want only owner message %d", asOwner.Messages, ownerSent.Message.ID)
	}
	asMember := search(member.ID)
	if asMember.Count != 1 || len(asMember.Messages) != 1 || asMember.Messages[0].ID != memberSent.Message.ID {
		t.Fatalf("member sent media = %+v, want only member message %d", asMember.Messages, memberSent.Message.ID)
	}
}
