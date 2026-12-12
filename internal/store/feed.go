package store

import (
	"context"
	"errors"

	"telesrv/internal/domain"
)

// ErrFeedCapExceeded is returned by SetFeedHiddenChannel / AddFeedNewsChannel when
// the viewer's set is already at MaxFeedChannels and the peer is not already a
// member, so the caller surfaces LIMIT_INVALID instead of a false success.
var ErrFeedCapExceeded = errors.New("feed cap exceeded")

// FeedPostFeedbackKind identifies the viewer's like/dislike verdict on a feed
// post. The value is persisted verbatim, so it must stay stable.
type FeedPostFeedbackKind string

const (
	FeedFeedbackLike    FeedPostFeedbackKind = "like"
	FeedFeedbackDislike FeedPostFeedbackKind = "dislike"
)

// FeedReadState is the per-(user, filter) read watermark of the feed. It mirrors
// a feedPosition: the newest item the viewer has read, ordered by
// (date, peer, id).
type FeedReadState struct {
	UserID   int64
	FilterID int
	Date     int
	Peer     domain.Peer
	MsgID    int
}

// FeedSettings is the per-user feed settings projection (Layer 237). It mirrors
// feedSettings: the source filters (ExcludeArchive/FilterIDs), the selected tab
// (OpenAdded) and view mode (ExpandedView), and the For-You translation
// preferences.
type FeedSettings struct {
	UserID                    int64
	ExcludeArchive            bool
	OpenAdded                 bool
	ExpandedView              bool
	FilterIDs                 []int
	ForYouTranslateToLang     string
	ForYouDoNotTranslateLangs []string
}

// FeedHiddenChannel is one channel the viewer has hidden from the feed
// (feed.hiddenChannel). HiddenAt is the unix time the channel was hidden.
type FeedHiddenChannel struct {
	UserID   int64
	Peer     domain.Peer
	HiddenAt int
}

// FeedNewsChannel is one channel the viewer added to their News "Added" feed
// (channels.joinChannel with for_news). AddedAt is the unix time it was added.
type FeedNewsChannel struct {
	UserID    int64
	ChannelID int64
	AddedAt   int
}

// FeedStore persists the Layer 235/237 feed state. It deliberately stores only
// per-user bookkeeping (read watermark, selected interest categories, per-post
// feedback, feed settings and the hidden-channel set); the posts themselves live
// in the channel store and are read through the channels/dialogs services.
type FeedStore interface {
	// GetFeedReadState loads the viewer's read watermark for a feed filter.
	// found=false means the viewer has never read the feed.
	GetFeedReadState(ctx context.Context, userID int64, filterID int) (FeedReadState, bool, error)
	// SetFeedReadState upserts the viewer's read watermark for a feed filter.
	SetFeedReadState(ctx context.Context, state FeedReadState) error

	// GetFeedPostFeedback loads the viewer's like/dislike verdict for one post.
	GetFeedPostFeedback(ctx context.Context, userID int64, peer domain.Peer, msgID int) (FeedPostFeedbackKind, bool, error)
	// SetFeedPostFeedback upserts the viewer's verdict for one post idempotently.
	SetFeedPostFeedback(ctx context.Context, userID int64, peer domain.Peer, msgID int, kind FeedPostFeedbackKind) error

	// GetFeedInterestCategories loads the viewer's selected interest category ids.
	GetFeedInterestCategories(ctx context.Context, userID int64) ([]int, error)
	// SetFeedInterestCategories replaces the viewer's selected interest category ids.
	SetFeedInterestCategories(ctx context.Context, userID int64, ids []int) error

	// GetFeedSettings loads the viewer's feed settings. found=false means the
	// viewer has never changed them and the defaults apply.
	GetFeedSettings(ctx context.Context, userID int64) (FeedSettings, bool, error)
	// SetFeedSettings replaces the viewer's feed settings.
	SetFeedSettings(ctx context.Context, settings FeedSettings) error
	// SetFeedOpenAdded updates only the selected-tab flag, so a concurrent
	// unrelated update is not overwritten.
	SetFeedOpenAdded(ctx context.Context, userID int64, openAdded bool) error
	// SetFeedExpandedView updates only the expanded-view flag.
	SetFeedExpandedView(ctx context.Context, userID int64, expandedView bool) error
	// SetFeedForYouSettings updates only the For-You translation preferences.
	// A nil translateToLang or doNotTranslateLangs leaves that field unchanged;
	// a non-nil empty doNotTranslateLangs clears it.
	SetFeedForYouSettings(ctx context.Context, userID int64, translateToLang *string, doNotTranslateLangs []string) error
	// SetFeedSources updates only the source-folder selection (the effective
	// FeedSourcesSettings), so it cannot clobber a concurrent unrelated update.
	SetFeedSources(ctx context.Context, userID int64, filterIDs []int, excludeArchive bool) error

	// ListFeedHiddenChannels lists up to limit of the channels the viewer has
	// hidden from the feed, newest first.
	ListFeedHiddenChannels(ctx context.Context, userID int64, limit int) ([]FeedHiddenChannel, error)
	// SetFeedHiddenChannel hides a channel from the feed, upserting hiddenAt. It
	// returns ErrFeedCapExceeded when the viewer's hidden set is already at
	// MaxFeedChannels and the peer is not already hidden.
	SetFeedHiddenChannel(ctx context.Context, userID int64, peer domain.Peer, hiddenAt int) error
	// DeleteFeedHiddenChannel unhides a channel from the feed (idempotent).
	DeleteFeedHiddenChannel(ctx context.Context, userID int64, peer domain.Peer) error
	// RemoveFeedHiddenChannelForChannel removes a channel from every viewer's
	// hidden set (channel deletion).
	RemoveFeedHiddenChannelForChannel(ctx context.Context, channelID int64) error

	// ListFeedNewsChannels lists up to limit of the channels the viewer added to
	// News, newest first. The Added feed is assembled from these.
	ListFeedNewsChannels(ctx context.Context, userID int64, limit int) ([]FeedNewsChannel, error)
	// AddFeedNewsChannel adds a channel to the viewer's News list (idempotent). It
	// returns ErrFeedCapExceeded when the viewer's News list is already at
	// MaxFeedChannels and the channel is not already present.
	AddFeedNewsChannel(ctx context.Context, userID, channelID int64, addedAt int) error
	// RemoveFeedNewsChannel removes a channel from the viewer's News list
	// (idempotent).
	RemoveFeedNewsChannel(ctx context.Context, userID, channelID int64) error
	// RemoveFeedNewsChannelForChannel removes a channel from every viewer's News
	// list (channel deletion).
	RemoveFeedNewsChannelForChannel(ctx context.Context, channelID int64) error
	// IsFeedNewsChannel reports whether the channel is in the viewer's News list.
	IsFeedNewsChannel(ctx context.Context, userID, channelID int64) (bool, error)
}
