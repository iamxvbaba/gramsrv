package memory

import (
	"sync"

	"telesrv/internal/domain"
	"telesrv/internal/store"
)

const firstMemoryChannelID int64 = 2000000000

type channelRandomKey struct {
	channelID int64
	userID    int64
	randomID  int64
}

type channelMessageReplayKey struct {
	channelID int64
	messageID int
}

type boostSlotKey struct {
	userID int64
	slot   int
}

type paidReactionCommandKey struct {
	userID   int64
	randomID int64
}

type memoryPaidReactionReceipt struct {
	fingerprint [32]byte
	createdAt   int
	result      domain.ChannelMessagePaidReactionResult
}

// channelReadWatermark is the channel-level public read watermark: the two highest
// read_inbox values any member has advanced. A sender's read_outbox is derived from it
// (the top1 owner themselves take top2). memoryMention is the state of one mention from
// the owner's perspective: topID enables topic filtering, and unread flipping to false
// means read, with the mentioned highlight kept permanently.
type memoryMention struct {
	topID  int
	unread bool
}

type channelReadWatermark struct {
	top1User int64
	top1     int
	top2     int
}

func (w channelReadWatermark) forSender(userID int64) int {
	if w.top1User == userID {
		return w.top2
	}
	return w.top1
}

func (w channelReadWatermark) advance(userID int64, maxID int) channelReadWatermark {
	switch {
	case w.top1User == userID:
		if maxID > w.top1 {
			w.top1 = maxID
		}
	case maxID >= w.top1:
		w.top2 = w.top1
		w.top1User = userID
		w.top1 = maxID
	case maxID > w.top2:
		w.top2 = maxID
	}
	return w
}

// ChannelStore is an in-memory channel/supergroup store for tests and local development.
type ChannelStore struct {
	mu        sync.RWMutex
	nextID    int64
	nextHash  int64
	channels  map[int64]domain.Channel
	members   map[int64]map[int64]domain.ChannelMember
	dialogs   map[int64]map[int64]domain.ChannelDialog
	topics    map[int64]map[int]domain.ChannelForumTopic
	messages  map[int64][]domain.ChannelMessage
	reactions map[int64]map[int]map[int64][]domain.ChannelMessagePeerReaction
	// paidReactions is the per-(channel,message,user) paid-reaction cumulative star count + anonymous flag.
	paidReactions        map[int64]map[int]map[int64]memoryPaidReaction
	paidReactionCommands map[paidReactionCommandKey]memoryPaidReactionReceipt
	top                  map[int64]map[string]domain.TopMessageReaction
	recent               map[int64]map[string]domain.RecentMessageReaction
	mentions             map[int64]map[int64]map[int]memoryMention
	msgViews             map[int64]map[int]int
	// msgViewers stores the first durable view time and source for each unique
	// viewer. Keeping the timestamp (instead of only a set membership bit) lets
	// stats produce real event-time graphs while preserving idempotent counts.
	msgViewers map[int64]map[int]map[int64]memoryChannelMessageView
	events     map[int64][]domain.ChannelUpdateEvent
	retention  map[int64]domain.ChannelUpdateRetentionCheckpoint
	// historyClearDates is the no-PTS recovery timestamp for a future
	// owner-local clear, keyed by channel then user. The member remains the
	// absolute boundary authority; this map only makes account difference
	// discovery bounded without scanning messages.
	historyClearDates      map[int64]map[int64]int
	adminLogs              map[int64][]domain.ChannelAdminLogEvent
	memberEvents           map[int64][]domain.ChannelMemberEvent
	invites                map[string]domain.ChannelInvite
	importers              map[int64]map[int64]domain.ChannelInviteImporter
	msgSeq                 map[int64]int
	ptsSeq                 map[int64]int
	logSeq                 map[int64]int64
	randomToID             map[channelRandomKey]int
	sendSnapshots          map[channelMessageReplayKey][]byte
	sendFingerprints       map[channelMessageReplayKey][]byte
	deleteReceipts         map[channelMessageReplayKey]*domain.ChannelUpdateEvent
	starsBalances          map[int64]int64
	channelStarsBalances   map[int64]int64
	starsLedger            store.PaidMessageChargeStore
	tonBalances            map[int64]int64
	channelTONBalances     map[int64]int64
	suggestedPostApprovals map[memorySuggestedPostKey]memorySuggestedPostApproval
	boostSlots             map[boostSlotKey]domain.PremiumBoostSlot
	readMarks              map[int64]channelReadWatermark
	// topicReads is the per-(channel,user,topic) read watermark (forum topics track read state independently and do not touch the channel-level member watermark).
	topicReads map[int64]map[int64]map[int]memoryTopicRead
	// polls is the shared poll authority (the same instance as MessageStore); when nil the poll path is treated as not wired up.
	polls            *PollStore
	usernameRegistry *CollectibleUsernameStore
	// storyStore/notifyStore/userStore are optional stats enrichments (story
	// metrics, EnabledNotifications and LanguagesGraph). Production PostgreSQL
	// reads the same tables directly.
	storyStore    *StoryStore
	notifyStore   *PasswordStore
	userStore     *UserStore
	userDirectory store.UserStore
	// statsRollups materializes complete UTC-day channel stats snapshots;
	// statsRollupLeases mirrors the PostgreSQL lease table used by the worker.
	statsRollups      map[int64]map[int]domain.ChannelStatsRollupDay
	statsRollupLeases map[string]memoryStatsRollupLease
	defaultJoinAs     map[channelDefaultJoinAsKey]domain.Peer
}

type channelDefaultJoinAsKey struct {
	userID    int64
	channelID int64
}

type memoryStatsRollupLease struct {
	owner   string
	expires int
}

type memoryChannelMessageView struct {
	Date   int
	Source domain.ChannelMessageViewSource
}

// AttachPollStore injects the shared poll authority.
func (s *ChannelStore) AttachPollStore(polls *PollStore) {
	s.polls = polls
}

// AttachUsernameRegistry gives the memory backend the same global username
// index the PostgreSQL stores share through peer_usernames.
func (s *ChannelStore) AttachUsernameRegistry(registry *CollectibleUsernameStore) {
	s.mu.Lock()
	s.usernameRegistry = registry
	s.mu.Unlock()
}

// AttachStoryStore enables broadcast stats story metrics and story pumps from
// the memory StoryStore. PostgreSQL reads the shared stories tables directly.
func (s *ChannelStore) AttachStoryStore(stories *StoryStore) {
	s.mu.Lock()
	s.storyStore = stories
	s.mu.Unlock()
}

// AttachNotifySettingsStore enables EnabledNotifications resolution from the
// memory PasswordStore's notify_settings map. When not attached, memory stats
// resolve every active member as enabled, matching default unmuted semantics.
func (s *ChannelStore) AttachNotifySettingsStore(notify *PasswordStore) {
	s.mu.Lock()
	s.notifyStore = notify
	s.mu.Unlock()
	if notify != nil {
		notify.setDeletedChannelChecker(func(channelID int64) bool {
			s.mu.RLock()
			defer s.mu.RUnlock()
			channel, ok := s.channels[channelID]
			return ok && channel.Deleted
		})
	}
}

// AttachUserStore enables LanguagesGraph aggregation from persisted memory
// user language codes. Without it every active member falls into the honest
// "unknown" bucket, matching users whose language was never observed.
func (s *ChannelStore) AttachUserStore(users *UserStore) {
	s.mu.Lock()
	s.userStore = users
	if users != nil {
		s.userDirectory = users
	} else {
		s.userDirectory = nil
	}
	s.mu.Unlock()
}

// AttachUserDirectory wires invite-importer query search to the shared user
// store through the generic store.UserStore interface. NewChannelStore also
// accepts a UserStore directly; Router wiring uses this generic hook.
func (s *ChannelStore) AttachUserDirectory(users store.UserStore) {
	s.mu.Lock()
	s.userDirectory = users
	s.mu.Unlock()
}

// AttachStarsLedger routes paid monoforum message charges through the shared
// Stars ledger so PaidMessagesChannelRevenue and balance reads agree with
// PostgreSQL instead of living in a ChannelStore-private map.
func (s *ChannelStore) AttachStarsLedger(ledger store.StarsStore) {
	charge, _ := ledger.(store.PaidMessageChargeStore)
	s.mu.Lock()
	s.starsLedger = charge
	s.mu.Unlock()
}

// NewChannelStore creates an in-memory ChannelStore. Optional user stores are
// attached immediately for invite-importer query search and stats language
// aggregation; callers may also attach one later with AttachUserStore.
func NewChannelStore(users ...*UserStore) *ChannelStore {
	var userStore *UserStore
	if len(users) > 0 {
		userStore = users[0]
	}
	var userDirectory store.UserStore
	if userStore != nil {
		userDirectory = userStore
	}
	return &ChannelStore{
		userStore:              userStore,
		userDirectory:          userDirectory,
		nextID:                 firstMemoryChannelID,
		nextHash:               900000000000,
		channels:               make(map[int64]domain.Channel),
		members:                make(map[int64]map[int64]domain.ChannelMember),
		dialogs:                make(map[int64]map[int64]domain.ChannelDialog),
		topics:                 make(map[int64]map[int]domain.ChannelForumTopic),
		messages:               make(map[int64][]domain.ChannelMessage),
		reactions:              make(map[int64]map[int]map[int64][]domain.ChannelMessagePeerReaction),
		paidReactions:          make(map[int64]map[int]map[int64]memoryPaidReaction),
		paidReactionCommands:   make(map[paidReactionCommandKey]memoryPaidReactionReceipt),
		top:                    make(map[int64]map[string]domain.TopMessageReaction),
		recent:                 make(map[int64]map[string]domain.RecentMessageReaction),
		mentions:               make(map[int64]map[int64]map[int]memoryMention),
		msgViews:               make(map[int64]map[int]int),
		msgViewers:             make(map[int64]map[int]map[int64]memoryChannelMessageView),
		events:                 make(map[int64][]domain.ChannelUpdateEvent),
		retention:              make(map[int64]domain.ChannelUpdateRetentionCheckpoint),
		historyClearDates:      make(map[int64]map[int64]int),
		adminLogs:              make(map[int64][]domain.ChannelAdminLogEvent),
		memberEvents:           make(map[int64][]domain.ChannelMemberEvent),
		invites:                make(map[string]domain.ChannelInvite),
		importers:              make(map[int64]map[int64]domain.ChannelInviteImporter),
		msgSeq:                 make(map[int64]int),
		ptsSeq:                 make(map[int64]int),
		logSeq:                 make(map[int64]int64),
		randomToID:             make(map[channelRandomKey]int),
		sendSnapshots:          make(map[channelMessageReplayKey][]byte),
		sendFingerprints:       make(map[channelMessageReplayKey][]byte),
		deleteReceipts:         make(map[channelMessageReplayKey]*domain.ChannelUpdateEvent),
		starsBalances:          make(map[int64]int64),
		channelStarsBalances:   make(map[int64]int64),
		tonBalances:            make(map[int64]int64),
		channelTONBalances:     make(map[int64]int64),
		suggestedPostApprovals: make(map[memorySuggestedPostKey]memorySuggestedPostApproval),
		boostSlots:             make(map[boostSlotKey]domain.PremiumBoostSlot),
		readMarks:              make(map[int64]channelReadWatermark),
		topicReads:             make(map[int64]map[int64]map[int]memoryTopicRead),
		statsRollups:           make(map[int64]map[int]domain.ChannelStatsRollupDay),
		statsRollupLeases:      make(map[string]memoryStatsRollupLease),
		defaultJoinAs:          make(map[channelDefaultJoinAsKey]domain.Peer),
	}
}
