package store

import (
	"context"

	"telesrv/internal/domain"
)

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

// FeedStore persists the Layer 235 feed state. It deliberately stores only
// per-user bookkeeping (read watermark, selected interest categories and per-post
// feedback); the posts themselves live in the channel store and are read through
// the channels/dialogs services.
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
}
