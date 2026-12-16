package domain

import "testing"

func TestStatsPeriodPreviousRangeIsHalfOpen(t *testing.T) {
	period := StatsPeriod{MinDate: 1_700_006_400, MaxDate: 1_700_611_200}
	if !period.Valid() {
		t.Fatalf("period should be valid: %+v", period)
	}
	if got, want := period.PreviousMinDate(), period.MinDate-(period.MaxDate-period.MinDate); got != want {
		t.Fatalf("PreviousMinDate() = %d, want %d", got, want)
	}
	if period.PreviousMinDate() >= period.MinDate {
		t.Fatalf("previous range must end at current MinDate: %+v", period)
	}
	if got := period.MaxDate - period.PreviousMinDate(); got != 2*(period.MaxDate-period.MinDate) {
		t.Fatalf("current+previous span = %d, want equal half-open periods", got)
	}
	if (StatsPeriod{MinDate: 10, MaxDate: 10}).Valid() {
		t.Fatalf("empty period must be invalid")
	}
	if (StatsPeriod{MinDate: 10, MaxDate: 10 + MaxChannelStatsDays*86400 + 1}).Valid() {
		t.Fatalf("period beyond max horizon must be invalid")
	}
}

func TestReactionEmotionMapping(t *testing.T) {
	cases := []struct {
		name     string
		reaction MessageReaction
		want     StatsReactionEmotion
	}{
		{"thumbs up", MessageReaction{Type: MessageReactionEmoji, Emoticon: "👍"}, StatsReactionEmotionPositive},
		{"heart with variation", MessageReaction{Type: MessageReactionEmoji, Emoticon: "❤️"}, StatsReactionEmotionPositive},
		{"fire", MessageReaction{Type: MessageReactionEmoji, Emoticon: "🔥"}, StatsReactionEmotionPositive},
		{"thumbs down", MessageReaction{Type: MessageReactionEmoji, Emoticon: "👎"}, StatsReactionEmotionNegative},
		{"broken heart", MessageReaction{Type: MessageReactionEmoji, Emoticon: "💔"}, StatsReactionEmotionNegative},
		{"unmapped emoji", MessageReaction{Type: MessageReactionEmoji, Emoticon: "🪼"}, StatsReactionEmotionOther},
		{"custom emoji", MessageReaction{Type: MessageReactionCustomEmoji, DocumentID: 42}, StatsReactionEmotionOther},
		{"empty", MessageReaction{}, StatsReactionEmotionOther},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ReactionEmotion(tc.reaction); got != tc.want {
				t.Fatalf("ReactionEmotion(%+v) = %q, want %q", tc.reaction, got, tc.want)
			}
		})
	}
	counts := AggregateReactionEmotions([]StatsReactionCount{
		{Reaction: MessageReaction{Type: MessageReactionEmoji, Emoticon: "👍"}, Count: 2},
		{Reaction: MessageReaction{Type: MessageReactionEmoji, Emoticon: "👎"}, Count: 1},
		{Reaction: MessageReaction{Type: MessageReactionCustomEmoji, DocumentID: 7}, Count: 3},
	})
	if counts[StatsReactionEmotionPositive] != 2 || counts[StatsReactionEmotionNegative] != 1 || counts[StatsReactionEmotionOther] != 3 {
		t.Fatalf("emotion aggregate = %+v", counts)
	}
	if len(counts) != 3 {
		t.Fatalf("emotion aggregate must keep all three buckets, got %+v", counts)
	}
}

func TestChannelStatsMessageKindClassification(t *testing.T) {
	doc := func(attrs ...DocumentAttribute) *Document {
		return &Document{ID: 1, Attributes: attrs}
	}
	cases := []struct {
		name string
		msg  ChannelMessage
		want string
	}{
		{"text", ChannelMessage{}, "text"},
		{"service", ChannelMessage{Action: &ChannelMessageAction{Type: ChannelActionChatJoined}}, "service"},
		{"photo", ChannelMessage{Media: &MessageMedia{Kind: MessageMediaKindPhoto}}, "photo"},
		{"poll", ChannelMessage{Media: &MessageMedia{Kind: MessageMediaKindPoll}}, "poll"},
		{"story", ChannelMessage{Media: &MessageMedia{Kind: MessageMediaKindStory}}, "story"},
		{"video", ChannelMessage{Media: &MessageMedia{Kind: MessageMediaKindDocument, Document: doc(DocumentAttribute{Kind: DocAttrVideo})}}, "video"},
		{"round video", ChannelMessage{Media: &MessageMedia{Kind: MessageMediaKindDocument, Document: doc(DocumentAttribute{Kind: DocAttrVideo, RoundMessage: true})}}, "round_video"},
		{"voice", ChannelMessage{Media: &MessageMedia{Kind: MessageMediaKindDocument, Document: doc(DocumentAttribute{Kind: DocAttrAudio, Voice: true})}}, "voice"},
		{"sticker", ChannelMessage{Media: &MessageMedia{Kind: MessageMediaKindDocument, Document: doc(DocumentAttribute{Kind: DocAttrSticker})}}, "sticker"},
		{"web page", ChannelMessage{Media: &MessageMedia{Kind: MessageMediaKindWebPage}}, "text"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ChannelStatsMessageKind(tc.msg); got != tc.want {
				t.Fatalf("ChannelStatsMessageKind() = %q, want %q", got, tc.want)
			}
		})
	}
}
