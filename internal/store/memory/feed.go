package memory

import (
	"context"
	"sort"
	"sync"

	"telesrv/internal/domain"
	"telesrv/internal/store"
)

// FeedStore is the in-memory store.FeedStore used by rpc tests.
type FeedStore struct {
	mu         sync.Mutex
	read       map[feedReadKey]store.FeedReadState
	feedback   map[feedFeedbackKey]store.FeedPostFeedbackKind
	categories map[int64][]int
	settings   map[int64]store.FeedSettings
	hidden     map[int64]map[feedHiddenKey]store.FeedHiddenChannel
	news       map[int64]map[int64]store.FeedNewsChannel
}

type feedHiddenKey struct {
	peerType domain.PeerType
	peerID   int64
}

type feedReadKey struct {
	userID   int64
	filterID int
}

type feedFeedbackKey struct {
	userID   int64
	peerType domain.PeerType
	peerID   int64
	msgID    int
}

func NewFeedStore() *FeedStore {
	return &FeedStore{
		read:       make(map[feedReadKey]store.FeedReadState),
		feedback:   make(map[feedFeedbackKey]store.FeedPostFeedbackKind),
		categories: make(map[int64][]int),
		settings:   make(map[int64]store.FeedSettings),
		hidden:     make(map[int64]map[feedHiddenKey]store.FeedHiddenChannel),
		news:       make(map[int64]map[int64]store.FeedNewsChannel),
	}
}

var _ store.FeedStore = (*FeedStore)(nil)

func (s *FeedStore) GetFeedReadState(_ context.Context, userID int64, filterID int) (store.FeedReadState, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, ok := s.read[feedReadKey{userID: userID, filterID: filterID}]
	if !ok {
		return store.FeedReadState{}, false, nil
	}
	return state, true, nil
}

func (s *FeedStore) SetFeedReadState(_ context.Context, state store.FeedReadState) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.read[feedReadKey{userID: state.UserID, filterID: state.FilterID}] = state
	return nil
}

func (s *FeedStore) GetFeedPostFeedback(_ context.Context, userID int64, peer domain.Peer, msgID int) (store.FeedPostFeedbackKind, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	kind, ok := s.feedback[feedFeedbackKey{userID: userID, peerType: peer.Type, peerID: peer.ID, msgID: msgID}]
	if !ok {
		return "", false, nil
	}
	return kind, true, nil
}

func (s *FeedStore) SetFeedPostFeedback(_ context.Context, userID int64, peer domain.Peer, msgID int, kind store.FeedPostFeedbackKind) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.feedback[feedFeedbackKey{userID: userID, peerType: peer.Type, peerID: peer.ID, msgID: msgID}] = kind
	return nil
}

func (s *FeedStore) GetFeedInterestCategories(_ context.Context, userID int64) ([]int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]int(nil), s.categories[userID]...), nil
}

func (s *FeedStore) SetFeedInterestCategories(_ context.Context, userID int64, ids []int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.categories[userID] = append([]int(nil), ids...)
	return nil
}

func (s *FeedStore) GetFeedSettings(_ context.Context, userID int64) (store.FeedSettings, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	settings, ok := s.settings[userID]
	if !ok {
		return store.FeedSettings{}, false, nil
	}
	return cloneFeedSettings(settings), true, nil
}

func (s *FeedStore) SetFeedSettings(_ context.Context, settings store.FeedSettings) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.settings[settings.UserID] = cloneFeedSettings(settings)
	return nil
}

func (s *FeedStore) ListFeedHiddenChannels(_ context.Context, userID int64, limit int) ([]store.FeedHiddenChannel, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	byPeer := s.hidden[userID]
	out := make([]store.FeedHiddenChannel, 0, len(byPeer))
	for _, entry := range byPeer {
		out = append(out, entry)
	}
	sortFeedHiddenChannels(out)
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (s *FeedStore) SetFeedHiddenChannel(_ context.Context, userID int64, peer domain.Peer, hiddenAt int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hidden[userID] == nil {
		s.hidden[userID] = make(map[feedHiddenKey]store.FeedHiddenChannel)
	}
	key := feedHiddenKey{peerType: peer.Type, peerID: peer.ID}
	// Enforce the cap atomically under the store lock: a new hide beyond
	// MaxFeedChannels is refused (a re-hide of an existing channel is not).
	if _, exists := s.hidden[userID][key]; !exists && len(s.hidden[userID]) >= domain.MaxFeedChannels {
		return nil
	}
	s.hidden[userID][key] = store.FeedHiddenChannel{
		UserID:   userID,
		Peer:     peer,
		HiddenAt: hiddenAt,
	}
	return nil
}

func (s *FeedStore) DeleteFeedHiddenChannel(_ context.Context, userID int64, peer domain.Peer) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.hidden[userID], feedHiddenKey{peerType: peer.Type, peerID: peer.ID})
	return nil
}

func (s *FeedStore) RemoveFeedHiddenChannelForChannel(_ context.Context, channelID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for userID, byPeer := range s.hidden {
		key := feedHiddenKey{peerType: domain.PeerTypeChannel, peerID: channelID}
		if _, ok := byPeer[key]; ok {
			delete(byPeer, key)
			if len(byPeer) == 0 {
				delete(s.hidden, userID)
			}
		}
	}
	return nil
}

func cloneFeedSettings(settings store.FeedSettings) store.FeedSettings {
	out := settings
	out.FilterIDs = append([]int(nil), settings.FilterIDs...)
	out.ForYouDoNotTranslateLangs = append([]string(nil), settings.ForYouDoNotTranslateLangs...)
	return out
}

// sortFeedHiddenChannels orders hidden channels newest first, then by peer id so
// the order is stable when hiddenAt ties.
func sortFeedHiddenChannels(entries []store.FeedHiddenChannel) {
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].HiddenAt != entries[j].HiddenAt {
			return entries[i].HiddenAt > entries[j].HiddenAt
		}
		if entries[i].Peer.Type != entries[j].Peer.Type {
			return entries[i].Peer.Type < entries[j].Peer.Type
		}
		return entries[i].Peer.ID < entries[j].Peer.ID
	})
}

func (s *FeedStore) ListFeedNewsChannels(_ context.Context, userID int64, limit int) ([]store.FeedNewsChannel, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	byChannel := s.news[userID]
	out := make([]store.FeedNewsChannel, 0, len(byChannel))
	for _, entry := range byChannel {
		out = append(out, entry)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].AddedAt != out[j].AddedAt {
			return out[i].AddedAt > out[j].AddedAt
		}
		return out[i].ChannelID < out[j].ChannelID
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (s *FeedStore) AddFeedNewsChannel(_ context.Context, userID, channelID int64, addedAt int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.news[userID] == nil {
		s.news[userID] = make(map[int64]store.FeedNewsChannel)
	}
	// Enforce the cap atomically under the store lock: a new channel beyond
	// MaxFeedChannels is refused (re-adding an existing one is not).
	if _, exists := s.news[userID][channelID]; !exists && len(s.news[userID]) >= domain.MaxFeedChannels {
		return nil
	}
	s.news[userID][channelID] = store.FeedNewsChannel{UserID: userID, ChannelID: channelID, AddedAt: addedAt}
	return nil
}

func (s *FeedStore) RemoveFeedNewsChannel(_ context.Context, userID, channelID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.news[userID], channelID)
	return nil
}

func (s *FeedStore) IsFeedNewsChannel(_ context.Context, userID, channelID int64) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.news[userID][channelID]
	return ok, nil
}

func (s *FeedStore) RemoveFeedNewsChannelForChannel(_ context.Context, channelID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for userID, byChannel := range s.news {
		if _, ok := byChannel[channelID]; ok {
			delete(byChannel, channelID)
			if len(byChannel) == 0 {
				delete(s.news, userID)
			}
		}
	}
	return nil
}

func (s *FeedStore) SetFeedOpenAdded(_ context.Context, userID int64, openAdded bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	settings := s.settings[userID]
	settings.UserID = userID
	settings.OpenAdded = openAdded
	s.settings[userID] = cloneFeedSettings(settings)
	return nil
}

func (s *FeedStore) SetFeedExpandedView(_ context.Context, userID int64, expandedView bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	settings := s.settings[userID]
	settings.UserID = userID
	settings.ExpandedView = expandedView
	s.settings[userID] = cloneFeedSettings(settings)
	return nil
}

func (s *FeedStore) SetFeedForYouSettings(_ context.Context, userID int64, translateToLang *string, doNotTranslateLangs []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	settings := s.settings[userID]
	settings.UserID = userID
	if translateToLang != nil {
		settings.ForYouTranslateToLang = *translateToLang
	}
	if doNotTranslateLangs != nil {
		settings.ForYouDoNotTranslateLangs = append(make([]string, 0, len(doNotTranslateLangs)), doNotTranslateLangs...)
	}
	s.settings[userID] = cloneFeedSettings(settings)
	return nil
}

func (s *FeedStore) SetFeedSources(_ context.Context, userID int64, filterIDs []int, excludeArchive bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	settings := s.settings[userID]
	settings.UserID = userID
	settings.ExcludeArchive = excludeArchive
	settings.FilterIDs = append(make([]int, 0, len(filterIDs)), filterIDs...)
	s.settings[userID] = cloneFeedSettings(settings)
	return nil
}
