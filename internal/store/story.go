package store

import (
	"context"

	"telesrv/internal/domain"
)

// StoryStore persists story snapshots and per-viewer story state.
type StoryStore interface {
	CreateStory(ctx context.Context, req domain.StoryCreateRequest) (domain.StoryCreateResult, error)
	UpsertStory(ctx context.Context, req domain.UpsertStoryRequest) (domain.Story, error)
	ListActiveStories(ctx context.Context, viewerUserID int64, hidden bool, now, limit int) (domain.StoryList, error)
	ListActiveStoriesPage(ctx context.Context, viewerUserID int64, hidden bool, now int, cursor domain.StoryListCursor, limit int) (domain.StoryList, error)
	ActiveStoriesDigest(ctx context.Context, viewerUserID int64, hidden bool, now int) (domain.StoryListDigest, error)
	ListOwnerActiveStories(ctx context.Context, owner domain.Peer, now, limit int) (domain.StoryList, error)
	GetPeerStories(ctx context.Context, viewerUserID int64, peer domain.Peer, now int) (domain.PeerStories, error)
	GetStoriesByID(ctx context.Context, viewerUserID int64, peer domain.Peer, ids []int, now int) (domain.StoryList, error)
	ListPinnedStories(ctx context.Context, viewerUserID int64, peer domain.Peer, offsetID, limit, now int) (domain.StoryList, error)
	HasPinnedStories(ctx context.Context, viewerUserID int64, peer domain.Peer, now int) (bool, error)
	ListStoriesArchive(ctx context.Context, viewerUserID int64, peer domain.Peer, offsetID, limit, now int) (domain.StoryList, error)
	ListReadStates(ctx context.Context, viewerUserID int64) ([]domain.StoryReadState, error)
	GetPeerMaxIDs(ctx context.Context, viewerUserID int64, peers []domain.Peer, now int) ([]domain.RecentStory, error)
	GetPeerHiddenStates(ctx context.Context, viewerUserID int64, peers []domain.Peer) (map[domain.Peer]bool, error)
	GetPeerStoryProjections(ctx context.Context, viewerUserID int64, peers []domain.Peer, now int) ([]domain.PeerStoryProjection, error)
	ActiveStoryPeerExpirations(ctx context.Context, peers []domain.Peer, now int) (map[domain.Peer]int, error)
	ListHiddenStoryPeers(ctx context.Context, viewerUserID int64) ([]domain.Peer, error)
	MarkRead(ctx context.Context, viewerUserID int64, peer domain.Peer, maxID, date int) (domain.StoryReadResult, error)
	IncrementViews(ctx context.Context, viewerUserID int64, peer domain.Peer, ids []int, date int) (int, error)
	SetReaction(ctx context.Context, viewerUserID int64, peer domain.Peer, storyID int, reaction *domain.MessageReaction, date int) (domain.StoryReactionResult, error)
	ListStoryViews(ctx context.Context, req domain.StoryViewListRequest) (domain.StoryViewList, error)
	ListStoryReactions(ctx context.Context, req domain.StoryReactionListRequest) (domain.StoryReactionList, error)
	ListStoryPublicForwards(ctx context.Context, req domain.StoryPublicForwardListRequest) (domain.StoryPublicForwardList, error)
	ListStoryViewerIDs(ctx context.Context, owner domain.Peer, storyID, limit int) ([]int64, error)
	EditStory(ctx context.Context, req domain.StoryEditRequest) (domain.StoryEditResult, error)
	DeleteStories(ctx context.Context, peer domain.Peer, ids []int, date int) (domain.StoryMutationResult, error)
	TogglePinned(ctx context.Context, peer domain.Peer, ids []int, pinned bool, date int) (domain.StoryMutationResult, error)
	TogglePinnedToTop(ctx context.Context, peer domain.Peer, ids []int) error
	SetPeerHidden(ctx context.Context, viewerUserID int64, peer domain.Peer, hidden bool) error
	SetAllStoriesHidden(ctx context.Context, viewerUserID int64, hidden bool, now int) error
	ListStoryAlbums(ctx context.Context, viewerUserID int64, owner domain.Peer) ([]domain.StoryAlbum, error)
	GetStoryAlbumStories(ctx context.Context, viewerUserID int64, owner domain.Peer, albumID, offset, limit, now int) (domain.StoryList, error)
	CreateStoryAlbum(ctx context.Context, req domain.StoryAlbumCreateRequest) (domain.StoryAlbum, error)
	UpdateStoryAlbum(ctx context.Context, req domain.StoryAlbumUpdateRequest) (domain.StoryAlbum, error)
	ReorderStoryAlbums(ctx context.Context, owner domain.Peer, order []int) error
	DeleteStoryAlbum(ctx context.Context, owner domain.Peer, albumID int) error
	AttachStoryToAlbums(ctx context.Context, owner domain.Peer, storyID int, albumIDs []int) (domain.Story, error)
}

// StoryLookupStore is the optional read-only story visibility capability used
// by callers (such as statistics validation) that must check existence without
// recording viewer exposures.
type StoryLookupStore interface {
	StoryExists(ctx context.Context, viewerUserID int64, peer domain.Peer, storyID int) (bool, error)
}

// StoryStatsStore is the optional statistics capability implemented by both
// production StoryStore backends.
type StoryStatsStore interface {
	GetStoryStats(ctx context.Context, req domain.StoryStatsRequest) (domain.StoryStats, error)
}

// ChannelStoryStatsStore is the optional channel-owner story aggregate
// capability used to enrich broadcast stats when the channel store has no
// direct story-store attachment.
type ChannelStoryStatsStore interface {
	GetChannelStoryStats(ctx context.Context, req domain.ChannelStoryStatsRequest) (domain.ChannelStoryStats, error)
}
