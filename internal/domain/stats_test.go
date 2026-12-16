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

func TestAggregateChannelStatsRollupPeriod(t *testing.T) {
	base := 1_700_006_400
	period := StatsPeriod{MinDate: base, MaxDate: base + 2*86400}
	previousStart := base - 2*86400
	hours := make([]int, 24)
	hours[3] = 1
	enabled := StatsPercentValue{Part: 7, Total: 11}
	current := []ChannelStatsRollupDay{
		{
			Day:                  ChannelStatsDay{Date: base, Members: 9, Messages: 2, Reactions: 3},
			Hours:                hours,
			MuteHistoryComplete:  true,
			EnabledNotifications: &StatsPercentValue{Part: 1, Total: 2},
			ActorListsComplete:   true,
			AdminActors: []ChannelStatsTopAdmin{
				{UserID: 7, Deleted: 2, Kicked: 1},
				{UserID: 8, Banned: 1},
			},
			InviterActors: []ChannelStatsTopInviter{{UserID: 7, Invitations: 2}},
		},
		{
			Day:                  ChannelStatsDay{Date: base + 86400, Members: 11, Messages: 3, Reactions: 4},
			Hours:                hours,
			MuteHistoryComplete:  true,
			EnabledNotifications: &enabled,
			ActorListsComplete:   true,
			AdminActors: []ChannelStatsTopAdmin{
				{UserID: 7, Deleted: 1, Banned: 2},
				{UserID: 9, Kicked: 3},
			},
			InviterActors: []ChannelStatsTopInviter{{UserID: 7, Invitations: 1}, {UserID: 9, Invitations: 4}},
		},
	}
	previous := []ChannelStatsRollupDay{
		{
			Day:   ChannelStatsDay{Date: previousStart, Members: 5, Messages: 1, Reactions: 2},
			Hours: hours,
		},
		{
			Day:   ChannelStatsDay{Date: previousStart + 86400, Members: 6, Messages: 4, Reactions: 6},
			Hours: hours,
		},
	}
	aggregate, ok := AggregateChannelStatsRollupPeriod(period, current, previous)
	if !ok {
		t.Fatal("complete aligned current and previous rollups were not aggregated")
	}
	if aggregate.Members.Current != 11 || aggregate.Members.Previous != 6 ||
		aggregate.Messages.Current != 5 || aggregate.Messages.Previous != 5 ||
		aggregate.ReactionsPerPost.Current != 1.4 || aggregate.ReactionsPerPost.Previous != 1.6 ||
		aggregate.EnabledNotifications == nil || aggregate.EnabledNotifications.Part != 7 ||
		aggregate.EnabledNotifications.Total != 11 || !aggregate.MuteHistoryComplete ||
		!aggregate.ActorListsComplete || len(aggregate.TopAdmins) != 3 ||
		aggregate.TopAdmins[0] != (ChannelStatsTopAdmin{UserID: 7, Deleted: 3, Kicked: 1, Banned: 2}) ||
		aggregate.TopAdmins[1] != (ChannelStatsTopAdmin{UserID: 9, Kicked: 3}) ||
		aggregate.TopAdmins[2] != (ChannelStatsTopAdmin{UserID: 8, Banned: 1}) ||
		len(aggregate.TopInviters) != 2 ||
		aggregate.TopInviters[0] != (ChannelStatsTopInviter{UserID: 9, Invitations: 4}) ||
		aggregate.TopInviters[1] != (ChannelStatsTopInviter{UserID: 7, Invitations: 3}) {
		t.Fatalf("aggregate = %+v", aggregate)
	}
	stats := ChannelStats{
		Period:               period,
		MuteHistoryComplete:  false,
		EnabledNotifications: StatsPercentValue{Part: 1, Total: 1},
		TopAdmins:            []ChannelStatsTopAdmin{{UserID: 99, Deleted: 9}},
		TopInviters:          []ChannelStatsTopInviter{{UserID: 99, Invitations: 9}},
	}
	ApplyChannelStatsRollupPeriodAggregate(&stats, aggregate)
	if stats.Members.Current != 11 || stats.Members.Previous != 6 ||
		stats.Messages.Current != 5 || stats.Messages.Previous != 5 ||
		stats.ReactionsPerPost.Current != 1.4 || stats.ReactionsPerPost.Previous != 1.6 ||
		stats.EnabledNotifications != enabled || !stats.MuteHistoryComplete ||
		len(stats.TopAdmins) != 3 || stats.TopAdmins[0].UserID != 7 ||
		len(stats.TopInviters) != 2 || stats.TopInviters[0].UserID != 9 {
		t.Fatalf("stats after aggregate = %+v", stats)
	}
	aggregate.EnabledNotifications.Part = 99
	if stats.EnabledNotifications.Part != 7 {
		t.Fatalf("applied enabled notifications aliased rollup aggregate: %+v", stats.EnabledNotifications)
	}
	if _, ok := AggregateChannelStatsRollupPeriod(period, current, previous[:1]); ok {
		t.Fatal("incomplete previous period rollups produced an aggregate")
	}
	incompleteMute := []ChannelStatsRollupDay{
		{Day: ChannelStatsDay{Date: base, Members: 9, Messages: 2}, Hours: hours},
		{Day: ChannelStatsDay{Date: base + 86400, Members: 11, Messages: 3}, Hours: hours},
	}
	aggregate, ok = AggregateChannelStatsRollupPeriod(period, incompleteMute, previous)
	if !ok || aggregate.MuteHistoryComplete || aggregate.ActorListsComplete {
		t.Fatalf("incomplete metadata aggregate = %+v ok=%v, want mute/actor false", aggregate, ok)
	}
	stats.MuteHistoryComplete = true
	ApplyChannelStatsRollupPeriodAggregate(&stats, aggregate)
	if !stats.MuteHistoryComplete || len(stats.TopAdmins) != 3 || len(stats.TopInviters) != 2 {
		t.Fatalf("applying an incomplete aggregate cleared complete fields: %+v", stats)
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
