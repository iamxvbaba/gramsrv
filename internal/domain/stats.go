package domain

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

const (
	// MaxChannelStatsDays bounds every aggregate query independently of the
	// client request.  The RPC currently requests seven days, while keeping a
	// small domain ceiling makes future callers safe by construction.
	MaxChannelStatsDays = 31
	// MaxChannelStatsTopPosters bounds the user hydration work at the RPC edge.
	MaxChannelStatsTopPosters = 10
	// MaxChannelStatsRecentPosts bounds correlated interaction aggregation.
	MaxChannelStatsRecentPosts = 10
	// MaxChannelStatsTopAdmins bounds admin-log actor aggregation.
	MaxChannelStatsTopAdmins = 10
	// MaxChannelStatsTopInviters bounds invite actor aggregation.
	MaxChannelStatsTopInviters = 10
	// MaxChannelStatsRollupActors bounds the per-day actor payload stored in a
	// rollup so a single day cannot materialize an unbounded actor table.
	MaxChannelStatsRollupActors = 100
	// MaxChannelMessagePublicForwards is Telegram's public-forwards page cap.
	MaxChannelMessagePublicForwards = 100
	// UnknownStatsLanguage is the honest aggregate bucket for members whose
	// client language has never been observed or is invalid.
	UnknownStatsLanguage = "unknown"
)

// ChannelStatsLanguageCount is one active-member language bucket for
// stats.broadcastStats / stats.megagroupStats LanguagesGraph.
type ChannelStatsLanguageCount struct {
	Language string
	Count    int
}

// BuildChannelStatsLanguages normalizes raw language buckets, folds empty or
// invalid values into UnknownStatsLanguage, and returns deterministic
// descending counts with language code tie-breaking.
func BuildChannelStatsLanguages(counts map[string]int) []ChannelStatsLanguageCount {
	merged := make(map[string]int, len(counts)+1)
	for language, count := range counts {
		if count <= 0 {
			continue
		}
		key := NormalizeUserLanguage(language)
		if key == "" {
			key = UnknownStatsLanguage
		}
		merged[key] += count
	}
	out := make([]ChannelStatsLanguageCount, 0, len(merged))
	for language, count := range merged {
		out = append(out, ChannelStatsLanguageCount{Language: language, Count: count})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Language < out[j].Language
	})
	return out
}

var ErrStatsOffsetInvalid = errors.New("stats offset invalid")

// StatsReactionEmotion is the client-facing reaction bucket used by the
// reactions-by-emotion graphs for channels, messages, and stories.
type StatsReactionEmotion string

const (
	StatsReactionEmotionPositive StatsReactionEmotion = "positive"
	StatsReactionEmotionNegative StatsReactionEmotion = "negative"
	StatsReactionEmotionOther    StatsReactionEmotion = "other"
)

// StatsReactionEmotionOrder is the deterministic series order for emotion graphs.
var StatsReactionEmotionOrder = []StatsReactionEmotion{
	StatsReactionEmotionPositive,
	StatsReactionEmotionNegative,
	StatsReactionEmotionOther,
}

// ReactionEmotion maps a stored reaction to Telegram's positive/negative/other
// emotion buckets. Custom emoji and unmapped emoji fall into "other" rather
// than being guessed. Variation selectors are ignored so "❤" and "❤️" match.
func ReactionEmotion(reaction MessageReaction) StatsReactionEmotion {
	if reaction.Type != MessageReactionEmoji && !(reaction.Type == "" && reaction.Emoticon != "") {
		return StatsReactionEmotionOther
	}
	key := strings.ReplaceAll(strings.TrimSpace(reaction.Emoticon), "\ufe0f", "")
	if _, ok := statsPositiveReactionEmojis[key]; ok {
		return StatsReactionEmotionPositive
	}
	if _, ok := statsNegativeReactionEmojis[key]; ok {
		return StatsReactionEmotionNegative
	}
	return StatsReactionEmotionOther
}

var statsPositiveReactionEmojis = map[string]struct{}{
	"👍": {}, "❤": {}, "🔥": {}, "🥰": {}, "👏": {}, "😁": {}, "🤩": {}, "🤗": {},
	"😍": {}, "😘": {}, "😊": {}, "😄": {}, "😃": {}, "😀": {}, "😎": {},
	"🥳": {}, "🎉": {}, "🎊": {}, "💯": {}, "🙏": {}, "👌": {}, "💪": {}, "🤝": {},
	"🫶": {}, "✨": {}, "🌟": {}, "💖": {}, "💕": {}, "💗": {}, "💓": {}, "💞": {},
	"💘": {}, "😇": {}, "😉": {}, "😋": {}, "👑": {}, "🏆": {}, "🚀": {}, "📈": {},
	"✅": {}, "🟢": {}, "🙌": {}, "👊": {}, "💐": {}, "🌹": {}, "🍾": {}, "🥂": {},
	"😂": {}, "🤣": {}, "😆": {}, "😅": {}, "☺": {}, "😌": {}, "🥹": {}, "🤍": {},
	"💙": {}, "💚": {}, "💛": {}, "🧡": {}, "💜": {}, "🩷": {}, "🏅": {}, "🎯": {},
}

var statsNegativeReactionEmojis = map[string]struct{}{
	"👎": {}, "💔": {}, "😢": {}, "😭": {}, "😔": {}, "😞": {}, "😟": {}, "😠": {},
	"😡": {}, "🤬": {}, "🤮": {}, "🤢": {}, "👿": {}, "💀": {}, "☠": {}, "😨": {},
	"😱": {}, "😰": {}, "😥": {}, "🥶": {}, "🤕": {}, "🤒": {}, "😵": {}, "😤": {},
	"😒": {}, "🙁": {}, "☹": {}, "😕": {}, "😬": {}, "😑": {}, "😖": {}, "😣": {},
	"🤦": {}, "🤷": {}, "🖕": {}, "🚮": {}, "❌": {}, "🔴": {}, "📉": {}, "😿": {},
	"🙀": {}, "😾": {}, "😩": {}, "😫": {}, "🥺": {}, "🤥": {}, "🤐": {}, "🙄": {},
}

// AggregateReactionEmotions folds per-reaction day buckets into the three
// emotion buckets while keeping zero-valued buckets present.
func AggregateReactionEmotions(counts []StatsReactionCount) map[StatsReactionEmotion]int {
	out := make(map[StatsReactionEmotion]int, len(StatsReactionEmotionOrder))
	for _, emotion := range StatsReactionEmotionOrder {
		out[emotion] = 0
	}
	for _, item := range counts {
		out[ReactionEmotion(item.Reaction)] += item.Count
	}
	return out
}

// StatsMessageKindCount is one message-kind bucket of a megagroup messages graph.
type StatsMessageKindCount struct {
	Kind  string
	Count int
}

// ChannelStatsMessageKindOrder is the deterministic stacked-bar series order.
var ChannelStatsMessageKindOrder = []string{
	"text", "photo", "video", "round_video", "gif", "music", "voice", "file",
	"poll", "story", "sticker", "other_media", "service",
}

// ChannelStatsMessageKind classifies one channel message for MessagesGraph.
// Service actions are "service"; plain text is "text"; media uses the same
// shared-media category rules as domain.ClassifyMediaCategories.
func ChannelStatsMessageKind(msg ChannelMessage) string {
	if msg.Action != nil {
		return "service"
	}
	if msg.Media == nil || msg.Media.IsZero() {
		return "text"
	}
	switch msg.Media.Kind {
	case MessageMediaKindPhoto:
		return "photo"
	case MessageMediaKindPoll:
		return "poll"
	case MessageMediaKindStory:
		return "story"
	case MessageMediaKindDocument:
		doc := msg.Media.Document
		if doc != nil && doc.IsStickerLike() {
			return "sticker"
		}
		for _, category := range ClassifyMediaCategories(msg.Media, msg.Entities) {
			switch category {
			case MediaCategoryPhoto:
				return "photo"
			case MediaCategoryVideo:
				return "video"
			case MediaCategoryRoundVideo:
				return "round_video"
			case MediaCategoryGif:
				return "gif"
			case MediaCategoryMusic:
				return "music"
			case MediaCategoryVoice:
				return "voice"
			case MediaCategoryFile:
				return "file"
			}
		}
		return "other_media"
	case MessageMediaKindWebPage:
		return "text"
	default:
		return "other_media"
	}
}

// StatsPeriod is a half-open Unix-second range [MinDate, MaxDate).  Previous
// values always use the equally sized range immediately before MinDate.
type StatsPeriod struct {
	MinDate int
	MaxDate int
}

func (p StatsPeriod) Valid() bool {
	return p.MinDate > 0 && p.MaxDate > p.MinDate &&
		p.MaxDate-p.MinDate <= MaxChannelStatsDays*86400
}

func (p StatsPeriod) PreviousMinDate() int {
	return p.MinDate - (p.MaxDate - p.MinDate)
}

// StatsValueAndPrev is one current-period value and its previous-period peer.
type StatsValueAndPrev struct {
	Current  float64
	Previous float64
}

// StatsReactionCount is one protocol-neutral reaction series value.
type StatsReactionCount struct {
	Reaction MessageReaction
	Count    int
}

// ChannelStatsDay is a UTC-day bucket. Date is the bucket start.
// Views, Shares, and Reactions are event-time daily graph series. Story fields
// are event-time story interactions for broadcast channels.
type ChannelStatsDay struct {
	Date            int
	Members         int
	NewMembers      int
	MutedMembers    int
	Messages        int
	Votes           int
	Viewers         int
	Posters         int
	Views           int
	Shares          int
	Reactions       int
	ByReaction      []StatsReactionCount
	MessageKinds    []StatsMessageKindCount
	NewSources      []ChannelStatsSourceCount
	ViewSources     []ChannelStatsViewSourceCount
	ActionsDeleted  int
	ActionsEdited   int
	ActionsBlocked  int
	StoryViews      int
	StoryShares     int
	StoryReactions  int
	StoryByReaction []StatsReactionCount
}

type ChannelStatsTopPoster struct {
	UserID   int64
	Messages int
	AvgChars int
}

type ChannelStatsTopAdmin struct {
	UserID  int64
	Deleted int
	Kicked  int
	Banned  int
}

type ChannelStatsTopInviter struct {
	UserID      int64
	Invitations int
}

type ChannelStatsRecentPost struct {
	MessageID int
	Date      int
	Views     int
	Forwards  int
	Reactions int
}

type ChannelStatsRecentStory struct {
	StoryID   int
	Date      int
	Views     int
	Forwards  int
	Reactions int
}

// ChannelStats is the durable minimum needed by broadcast/megagroup stats.
// Unsupported Telegram dimensions (language, view/invite sources, mute
// history, IV sources) are deliberately absent so the RPC edge can return
// statsGraphError instead of manufacturing zero-valued facts.
type ChannelStats struct {
	Channel              Channel
	Period               StatsPeriod
	Members              StatsValueAndPrev
	Messages             StatsValueAndPrev
	Viewers              StatsValueAndPrev
	Posters              StatsValueAndPrev
	ViewsPerPost         StatsValueAndPrev
	SharesPerPost        StatsValueAndPrev
	ReactionsPerPost     StatsValueAndPrev
	ViewsPerStory        StatsValueAndPrev
	SharesPerStory       StatsValueAndPrev
	ReactionsPerStory    StatsValueAndPrev
	EnabledNotifications StatsPercentValue
	MuteHistoryComplete  bool
	Days                 []ChannelStatsDay
	TopHours             []int // length 24, UTC hours
	Weekdays             []int // length 7, 0=Sunday .. 6=Saturday UTC
	TopPosters           []ChannelStatsTopPoster
	TopAdmins            []ChannelStatsTopAdmin
	TopInviters          []ChannelStatsTopInviter
	Languages            []ChannelStatsLanguageCount
	RecentPosts          []ChannelStatsRecentPost
	RecentStories        []ChannelStatsRecentStory
	// StoryStatsResolved reports that the channel store filled story metrics
	// from its own story store/table. The RPC edge may fill the same fields from
	// the Stories service when a memory ChannelStore was not wired to it.
	StoryStatsResolved bool
}

// ChannelStoryStats is the channel-owned story slice used to enrich broadcast
// stats from the Stories service when the channel store cannot see stories.
type ChannelStoryStats struct {
	ViewsPerStory     StatsValueAndPrev
	SharesPerStory    StatsValueAndPrev
	ReactionsPerStory StatsValueAndPrev
	Days              []ChannelStatsDay
	RecentStories     []ChannelStatsRecentStory
}

type ChannelStoryStatsRequest struct {
	ViewerUserID int64
	Owner        Peer
	Period       StatsPeriod
}

// StatsPercentValue mirrors Telegram's part/total percentage pair. Clients
// derive the percentage from part/total; both values are counts here.
type StatsPercentValue struct {
	Part  float64
	Total float64
}

type ChannelStatsRequest struct {
	ViewerUserID int64
	ChannelID    int64
	Period       StatsPeriod
}

// ChannelStatsRollupDay is one materialized UTC-day snapshot for a channel.
// Day is the same shape returned by direct stats aggregation, and Hours holds
// the 24-slot activity histogram selected for the channel kind (view hours for
// broadcast channels, message hours for megagroups). MuteHistoryComplete and
// EnabledNotifications snapshot the notification metadata resolved when the
// day was materialized so fully-covered aligned periods can avoid direct
// notification queries.
type ChannelStatsRollupDay struct {
	Day                  ChannelStatsDay          `json:"day"`
	Hours                []int                    `json:"hours,omitempty"`
	MuteHistoryComplete  bool                     `json:"mute_history_complete,omitempty"`
	EnabledNotifications *StatsPercentValue       `json:"enabled_notifications,omitempty"`
	ActorListsComplete   bool                     `json:"actor_lists_complete,omitempty"`
	AdminActors          []ChannelStatsTopAdmin   `json:"admin_actors,omitempty"`
	InviterActors        []ChannelStatsTopInviter `json:"inviter_actors,omitempty"`
}

// ChannelStatsRollupRefreshRequest asks a store to materialize complete UTC
// days for one channel under a distributed lease. Period must be day aligned
// for deterministic per-day snapshots.
type ChannelStatsRollupRefreshRequest struct {
	ChannelID int64
	Period    StatsPeriod
	Owner     string
	LeaseTTL  int
	Now       int
}

// ChannelStatsRollupRefreshResult reports whether the lease was acquired and
// how many day snapshots were written.
type ChannelStatsRollupRefreshResult struct {
	Acquired    bool
	DaysWritten int
}

// CloneChannelStatsDay returns a deep copy of a day bucket.
func CloneChannelStatsDay(day ChannelStatsDay) ChannelStatsDay {
	clone := day
	clone.ByReaction = append([]StatsReactionCount(nil), day.ByReaction...)
	clone.MessageKinds = append([]StatsMessageKindCount(nil), day.MessageKinds...)
	clone.NewSources = append([]ChannelStatsSourceCount(nil), day.NewSources...)
	clone.ViewSources = append([]ChannelStatsViewSourceCount(nil), day.ViewSources...)
	clone.StoryByReaction = append([]StatsReactionCount(nil), day.StoryByReaction...)
	return clone
}

// CloneChannelStatsRollupDay returns a deep copy of one rollup row.
func CloneChannelStatsRollupDay(rollup ChannelStatsRollupDay) ChannelStatsRollupDay {
	clone := ChannelStatsRollupDay{
		Day:                 CloneChannelStatsDay(rollup.Day),
		Hours:               append([]int(nil), rollup.Hours...),
		MuteHistoryComplete: rollup.MuteHistoryComplete,
		ActorListsComplete:  rollup.ActorListsComplete,
		AdminActors:         append([]ChannelStatsTopAdmin(nil), rollup.AdminActors...),
		InviterActors:       append([]ChannelStatsTopInviter(nil), rollup.InviterActors...),
	}
	if rollup.EnabledNotifications != nil {
		value := *rollup.EnabledNotifications
		clone.EnabledNotifications = &value
	}
	return clone
}

func coveredChannelStatsRollups(period StatsPeriod, rollups []ChannelStatsRollupDay) ([]ChannelStatsRollupDay, bool) {
	if !period.Valid() || period.MinDate%86400 != 0 || period.MaxDate%86400 != 0 {
		return nil, false
	}
	needed := (period.MaxDate - period.MinDate) / 86400
	if needed <= 0 {
		return nil, false
	}
	byDay := make(map[int]ChannelStatsRollupDay, needed)
	for _, rollup := range rollups {
		day := rollup.Day.Date
		if day < period.MinDate || day >= period.MaxDate || day%86400 != 0 || len(rollup.Hours) != 24 {
			continue
		}
		byDay[day] = CloneChannelStatsRollupDay(rollup)
	}
	if len(byDay) != needed {
		return nil, false
	}
	ordered := make([]ChannelStatsRollupDay, 0, needed)
	for day := period.MinDate; day < period.MaxDate; day += 86400 {
		rollup, ok := byDay[day]
		if !ok {
			return nil, false
		}
		ordered = append(ordered, rollup)
	}
	return ordered, true
}

// ChannelStatsRollupsCoverPeriod reports whether rollups contain a complete,
// day-aligned snapshot (including its 24-slot activity histogram) for every day
// in period. Only then can a stats read skip direct day-bucket queries.
func ChannelStatsRollupsCoverPeriod(period StatsPeriod, rollups []ChannelStatsRollupDay) bool {
	_, ok := coveredChannelStatsRollups(period, rollups)
	return ok
}

// ChannelStatsRollupPeriodAggregate holds the period-level values that can be
// derived exactly from materialized UTC-day snapshots when both the current and
// previous periods are fully covered. Distinct-across-days metrics and
// cohort-based averages still use bounded direct queries.
type ChannelStatsRollupPeriodAggregate struct {
	Members              StatsValueAndPrev
	Messages             StatsValueAndPrev
	ReactionsPerPost     StatsValueAndPrev
	EnabledNotifications *StatsPercentValue
	MuteHistoryComplete  bool
	ActorListsComplete   bool
	TopAdmins            []ChannelStatsTopAdmin
	TopInviters          []ChannelStatsTopInviter
}

func statsAverage(current, currentCount, previous, previousCount int) StatsValueAndPrev {
	var out StatsValueAndPrev
	if currentCount > 0 {
		out.Current = float64(current) / float64(currentCount)
	}
	if previousCount > 0 {
		out.Previous = float64(previous) / float64(previousCount)
	}
	return out
}

// AggregateChannelStatsRollupPeriod derives additive period-level values from
// complete day-aligned rollups for period and its equal-length previous period.
// It returns false when either period is not fully covered, so callers can keep
// the direct path on partial ranges or legacy rollup rows.
func AggregateChannelStatsRollupPeriod(
	period StatsPeriod,
	currentRollups []ChannelStatsRollupDay,
	previousRollups []ChannelStatsRollupDay,
) (ChannelStatsRollupPeriodAggregate, bool) {
	previousPeriod := StatsPeriod{MinDate: period.PreviousMinDate(), MaxDate: period.MinDate}
	if !period.Valid() || !previousPeriod.Valid() {
		return ChannelStatsRollupPeriodAggregate{}, false
	}
	current, ok := coveredChannelStatsRollups(period, currentRollups)
	if !ok {
		return ChannelStatsRollupPeriodAggregate{}, false
	}
	previous, ok := coveredChannelStatsRollups(previousPeriod, previousRollups)
	if !ok {
		return ChannelStatsRollupPeriodAggregate{}, false
	}
	var currentMessages, previousMessages, currentReactions, previousReactions int
	muteComplete := true
	actorListsComplete := true
	adminsByID := make(map[int64]ChannelStatsTopAdmin)
	invitersByID := make(map[int64]int)
	for _, rollup := range current {
		currentMessages += rollup.Day.Messages
		currentReactions += rollup.Day.Reactions
		if !rollup.MuteHistoryComplete {
			muteComplete = false
		}
		if !rollup.ActorListsComplete {
			actorListsComplete = false
		}
		for _, item := range rollup.AdminActors {
			if item.UserID == 0 {
				continue
			}
			merged := adminsByID[item.UserID]
			merged.UserID = item.UserID
			merged.Deleted += item.Deleted
			merged.Kicked += item.Kicked
			merged.Banned += item.Banned
			adminsByID[item.UserID] = merged
		}
		for _, item := range rollup.InviterActors {
			if item.UserID == 0 || item.Invitations <= 0 {
				continue
			}
			invitersByID[item.UserID] += item.Invitations
		}
	}
	for _, rollup := range previous {
		previousMessages += rollup.Day.Messages
		previousReactions += rollup.Day.Reactions
	}
	aggregate := ChannelStatsRollupPeriodAggregate{
		Members: StatsValueAndPrev{
			Current:  float64(current[len(current)-1].Day.Members),
			Previous: float64(previous[len(previous)-1].Day.Members),
		},
		Messages: StatsValueAndPrev{
			Current:  float64(currentMessages),
			Previous: float64(previousMessages),
		},
		ReactionsPerPost:    statsAverage(currentReactions, currentMessages, previousReactions, previousMessages),
		MuteHistoryComplete: muteComplete,
		ActorListsComplete:  actorListsComplete,
	}
	if actorListsComplete {
		admins := make([]ChannelStatsTopAdmin, 0, len(adminsByID))
		for _, item := range adminsByID {
			admins = append(admins, item)
		}
		sort.Slice(admins, func(i, j int) bool {
			left := admins[i].Deleted + admins[i].Kicked + admins[i].Banned
			right := admins[j].Deleted + admins[j].Kicked + admins[j].Banned
			if left != right {
				return left > right
			}
			return admins[i].UserID < admins[j].UserID
		})
		if len(admins) > MaxChannelStatsTopAdmins {
			admins = admins[:MaxChannelStatsTopAdmins]
		}
		inviters := make([]ChannelStatsTopInviter, 0, len(invitersByID))
		for userID, count := range invitersByID {
			inviters = append(inviters, ChannelStatsTopInviter{UserID: userID, Invitations: count})
		}
		sort.Slice(inviters, func(i, j int) bool {
			if inviters[i].Invitations != inviters[j].Invitations {
				return inviters[i].Invitations > inviters[j].Invitations
			}
			return inviters[i].UserID < inviters[j].UserID
		})
		if len(inviters) > MaxChannelStatsTopInviters {
			inviters = inviters[:MaxChannelStatsTopInviters]
		}
		aggregate.TopAdmins = admins
		aggregate.TopInviters = inviters
	}
	if last := current[len(current)-1]; last.EnabledNotifications != nil {
		value := *last.EnabledNotifications
		aggregate.EnabledNotifications = &value
	}
	return aggregate, true
}

// ApplyChannelStatsRollupPeriodAggregate replaces period-level fields with the
// rollup-derived aggregate. EnabledNotifications is only replaced when the
// materialized rollup carried a snapshot; a complete mute history is only
// upgraded to true, never cleared.
func ApplyChannelStatsRollupPeriodAggregate(stats *ChannelStats, aggregate ChannelStatsRollupPeriodAggregate) {
	if stats == nil {
		return
	}
	stats.Members = aggregate.Members
	stats.Messages = aggregate.Messages
	stats.ReactionsPerPost = aggregate.ReactionsPerPost
	if aggregate.EnabledNotifications != nil {
		value := *aggregate.EnabledNotifications
		stats.EnabledNotifications = value
	}
	if aggregate.MuteHistoryComplete {
		stats.MuteHistoryComplete = true
	}
	if aggregate.ActorListsComplete {
		stats.TopAdmins = append([]ChannelStatsTopAdmin(nil), aggregate.TopAdmins...)
		stats.TopInviters = append([]ChannelStatsTopInviter(nil), aggregate.TopInviters...)
	}
}

// ApplyChannelStatsRollups overlays materialized day snapshots onto a
// directly-computed stats result. Only fully-covered UTC-day buckets are
// replaced, so partial boundary days keep their direct event-time values.
// When every requested day is covered, the period TopHours and Weekdays
// aggregates are also rebuilt from the rollup rows. The return value is the
// number of replaced days.
func ApplyChannelStatsRollups(stats *ChannelStats, rollups []ChannelStatsRollupDay) int {
	if stats == nil || len(rollups) == 0 || len(stats.Days) == 0 {
		return 0
	}
	byDate := make(map[int]ChannelStatsRollupDay, len(rollups))
	for _, rollup := range rollups {
		if rollup.Day.Date != 0 {
			byDate[rollup.Day.Date] = rollup
		}
	}
	replaced := 0
	used := make([]ChannelStatsRollupDay, 0, len(stats.Days))
	for i := range stats.Days {
		day := stats.Days[i]
		if day.Date < stats.Period.MinDate || day.Date+86400 > stats.Period.MaxDate {
			continue
		}
		rollup, ok := byDate[day.Date]
		if !ok {
			continue
		}
		stats.Days[i] = CloneChannelStatsDay(rollup.Day)
		replaced++
		used = append(used, rollup)
	}
	if replaced == 0 || replaced != len(stats.Days) {
		return replaced
	}
	weekdays := make([]int, 7)
	hours := make([]int, 24)
	hoursComplete := true
	for _, rollup := range used {
		weekday := (rollup.Day.Date/86400 + 4) % 7
		if weekday < 0 || weekday >= 7 {
			continue
		}
		weekdays[weekday] += rollup.Day.Messages
		if len(rollup.Hours) != 24 {
			hoursComplete = false
			continue
		}
		for i := 0; i < 24; i++ {
			hours[i] += rollup.Hours[i]
		}
	}
	stats.Weekdays = weekdays
	if hoursComplete {
		stats.TopHours = hours
	}
	return replaced
}

// ChannelMessageStats contains event-time view and reaction buckets for one
// existing channel message.
type ChannelMessageStats struct {
	Channel Channel
	Message ChannelMessage
	Period  StatsPeriod
	Days    []ChannelStatsDay
}

type ChannelMessageStatsRequest struct {
	ViewerUserID int64
	ChannelID    int64
	MessageID    int
	Period       StatsPeriod
}

// StoryStats contains event-time view/share/reaction buckets for one existing
// story. Views use the preserved story view date while reactions use their
// separately persisted reaction date.
type StoryStats struct {
	Owner   Peer
	StoryID int
	Story   Story
	Period  StatsPeriod
	Days    []ChannelStatsDay
}

type StoryStatsRequest struct {
	ViewerUserID int64
	Owner        Peer
	StoryID      int
	Period       StatsPeriod
}

// PollStats contains event-time vote buckets for one poll. Votes come from
// durable poll_vote_events rows: every accepted non-empty vote submission
// (including re-votes that change options) counts on its UTC event day, while
// retractions are recorded separately and do not count as votes. Rows written
// before the event ledger existed are backfilled from their stored vote_date.
type PollStats struct {
	PollID int64
	Period StatsPeriod
	Days   []ChannelStatsDay
}

type PollStatsRequest struct {
	PollID int64
	Period StatsPeriod
}

// ChannelMessagePublicForwardListRequest pages public channel/supergroup
// messages whose forward header identifies one exact source channel post.
type ChannelMessagePublicForwardListRequest struct {
	ViewerUserID int64
	ChannelID    int64
	MessageID    int
	Offset       string
	Limit        int
}

type ChannelMessagePublicForwardList struct {
	Count      int
	Messages   []ChannelMessage
	NextOffset string
}

// ChannelMessagePublicForwardCursor is ordered by date DESC, destination
// channel ASC, message id DESC.  A versioned textual form is intentionally
// opaque to clients while staying easy to validate and log.
type ChannelMessagePublicForwardCursor struct {
	Date      int
	ChannelID int64
	MessageID int
}

func ParseChannelMessagePublicForwardCursor(offset string) (ChannelMessagePublicForwardCursor, error) {
	if offset == "" {
		return ChannelMessagePublicForwardCursor{}, nil
	}
	parts := strings.Split(offset, ":")
	if len(parts) != 4 || parts[0] != "cmf1" {
		return ChannelMessagePublicForwardCursor{}, ErrStatsOffsetInvalid
	}
	date, err1 := strconv.Atoi(parts[1])
	channelID, err2 := strconv.ParseInt(parts[2], 10, 64)
	messageID, err3 := strconv.Atoi(parts[3])
	if err1 != nil || err2 != nil || err3 != nil || date <= 0 || channelID <= 0 ||
		messageID <= 0 || messageID > MaxMessageBoxID {
		return ChannelMessagePublicForwardCursor{}, ErrStatsOffsetInvalid
	}
	return ChannelMessagePublicForwardCursor{Date: date, ChannelID: channelID, MessageID: messageID}, nil
}

func FormatChannelMessagePublicForwardCursor(message ChannelMessage) string {
	if message.Date <= 0 || message.ChannelID <= 0 || message.ID <= 0 {
		return ""
	}
	return fmt.Sprintf("cmf1:%d:%d:%d", message.Date, message.ChannelID, message.ID)
}
