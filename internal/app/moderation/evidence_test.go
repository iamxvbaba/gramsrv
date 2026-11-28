package moderation

import (
	"context"
	"math"
	"strings"
	"testing"

	"telesrv/internal/domain"
	"telesrv/internal/store/memory"
)

// A message whose media cannot be serialised (NaN coordinates) must surface the
// marshal error instead of being accepted with empty evidence. Regression for
// the shadowed err in ReportReaction: the private-branch error used to be
// assigned to the inner err and the post-switch check read the outer one.
func TestReportReactionSurfacesEvidenceMarshalError(t *testing.T) {
	reader := staticReactionReader{result: domain.PrivateMessageReactionsResult{Messages: []domain.Message{{
		ID:   7,
		Peer: domain.Peer{Type: domain.PeerTypeUser, ID: 200},
		Media: &domain.MessageMedia{
			Kind: domain.MessageMediaKindGeo,
			Geo:  &domain.MessageGeoPoint{Lat: math.NaN(), Long: 1},
		},
		Reactions: &domain.ChannelMessageReactions{Recent: []domain.ChannelMessagePeerReaction{{
			UserID:   300,
			Reaction: domain.MessageReaction{Type: domain.MessageReactionEmoji, Emoticon: "👍"},
			Date:     1,
		}}},
	}}}}
	service := NewService(memory.NewModerationReportStore(), WithMessageReaders(reader, nil))
	_, _, err := service.ReportReaction(context.Background(), domain.ModerationReactionReportRequest{
		ReporterUserID: 100,
		Target:         domain.Peer{Type: domain.PeerTypeUser, ID: 200},
		MessageID:      7,
		ReactorUserID:  300,
	})
	if err == nil || !strings.Contains(err.Error(), "marshal reaction evidence") {
		t.Fatalf("err = %v, want the reaction evidence marshal error", err)
	}
}

type staticReactionReader struct {
	result domain.PrivateMessageReactionsResult
}

func (staticReactionReader) GetMessages(context.Context, int64, []int) (domain.MessageList, error) {
	return domain.MessageList{}, nil
}

func (r staticReactionReader) GetMessageReactions(context.Context, int64, domain.PrivateMessageReactionsRequest) (domain.PrivateMessageReactionsResult, error) {
	return r.result, nil
}
