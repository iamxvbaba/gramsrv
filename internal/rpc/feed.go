package rpc

import (
	"context"
	"encoding/binary"
	"fmt"
	"hash/fnv"
	"math"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tgerr"
	"github.com/iamxvbaba/td/tlprofile"
	"go.uber.org/zap"

	"telesrv/internal/domain"
	"telesrv/internal/store"
)

// The Layer 235 feed subsystem. A feed is the recent channel posts visible to
// the viewer. getFeed pages the viewer's joined channels using a
// (date, peer, id) cursor; getForYou recommends recent posts from public
// broadcast channels. Both are assembled from the channels/dialogs services --
// the feed store persists only per-user state (read watermark, selected interest
// categories, per-post feedback). These methods allocate no PTS: readFeed
// returns updateReadFeed without a pts and the like/dislike calls are plain
// idempotent bookkeeping.

func (r *Router) registerFeed(d *tlprofile.Dispatcher) {
	gateFeedHandler(r, d, tlprofile.SemanticMethodFeedGetFeed, func(ctx context.Context, req *tg.FeedGetFeedRequest) (any, error) {
		return r.onFeedGetFeed(ctx, req)
	})
	gateFeedHandler(r, d, tlprofile.SemanticMethodFeedReadFeed, func(ctx context.Context, req *tg.FeedReadFeedRequest) (any, error) {
		return r.onFeedReadFeed(ctx, req)
	})
	gateFeedHandler(r, d, tlprofile.SemanticMethodFeedGetForYou, func(ctx context.Context, req *tg.FeedGetForYouRequest) (any, error) {
		return r.onFeedGetForYou(ctx, req)
	})
	gateFeedHandler(r, d, tlprofile.SemanticMethodFeedGetInterestCategories, func(ctx context.Context, req *tg.FeedGetInterestCategoriesRequest) (any, error) {
		return r.onFeedGetInterestCategories(ctx, req)
	})
	gateFeedHandler(r, d, tlprofile.SemanticMethodFeedSetInterestCategories, func(ctx context.Context, req *tg.FeedSetInterestCategoriesRequest) (any, error) {
		return r.onFeedSetInterestCategories(ctx, req)
	})
	gateFeedHandler(r, d, tlprofile.SemanticMethodFeedLikePost, func(ctx context.Context, req *tg.FeedLikePostRequest) (any, error) {
		return r.onFeedLikePost(ctx, req)
	})
	gateFeedHandler(r, d, tlprofile.SemanticMethodFeedDislikePost, func(ctx context.Context, req *tg.FeedDislikePostRequest) (any, error) {
		return r.onFeedDislikePost(ctx, req)
	})
	// messages.reportFeedEvents is a Layer 235 feed telemetry call, not a feed.*
	// method; the News-feed mode gates feed.* and channels.joinChannel for_news, so
	// this stays ungated (gating it would change a pre-existing method's behavior).
	registerRPC[*tg.MessagesReportFeedEventsRequest](d, tlprofile.SemanticMethodMessagesReportFeedEvents, func(ctx context.Context, req *tg.MessagesReportFeedEventsRequest) (any, error) {
		return r.onMessagesReportFeedEvents(ctx, req)
	})
}

// feedPos is the protocol-agnostic ordering key of a feed item. It mirrors
// feedPosition and is ordered by (date, peer, id).
type feedPos struct {
	date     int
	peerType domain.PeerType
	peerID   int64
	id       int
}

func feedPosFromTL(p tg.FeedPosition) feedPos {
	out := feedPos{date: p.Date, id: p.ID}
	switch peer := p.Peer.(type) {
	case *tg.PeerUser:
		out.peerType, out.peerID = domain.PeerTypeUser, peer.UserID
	case *tg.PeerChannel:
		out.peerType, out.peerID = domain.PeerTypeChannel, peer.ChannelID
	}
	return out
}

func (p feedPos) tg() tg.FeedPosition {
	return tg.FeedPosition{
		Date: p.date,
		Peer: tgPeer(domain.Peer{Type: p.peerType, ID: p.peerID}),
		ID:   p.id,
	}
}

// valid reports whether the position has a peer that can be encoded on the wire.
func (p feedPos) valid() bool {
	return p.peerID != 0 && (p.peerType == domain.PeerTypeUser || p.peerType == domain.PeerTypeChannel)
}

// domainPeerFromTLPeer converts a feed position peer, reporting whether it is a
// supported (encodable) peer.
func domainPeerFromTLPeer(peer tg.PeerClass) (domain.Peer, bool) {
	switch p := peer.(type) {
	case *tg.PeerUser:
		return domain.Peer{Type: domain.PeerTypeUser, ID: p.UserID}, p.UserID != 0
	case *tg.PeerChannel:
		return domain.Peer{Type: domain.PeerTypeChannel, ID: p.ChannelID}, p.ChannelID != 0
	default:
		return domain.Peer{}, false
	}
}

// compareFeedPos orders oldest first: a negative result means a is older than b.
func compareFeedPos(a, b feedPos) int {
	switch {
	case a.date != b.date:
		return compareInt(a.date, b.date)
	case a.peerType != b.peerType:
		if a.peerType < b.peerType {
			return -1
		}
		return 1
	case a.peerID != b.peerID:
		return compareInt64(a.peerID, b.peerID)
	default:
		return compareInt(a.id, b.id)
	}
}

func compareInt(a, b int) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

func compareInt64(a, b int64) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

func channelMessageFeedPos(m domain.ChannelMessage) feedPos {
	return feedPos{date: m.Date, peerType: domain.PeerTypeChannel, peerID: m.ChannelID, id: m.ID}
}

// feedPageWindow slices a newest-first candidate list into the page selected by
// (anchor, add_offset), mirroring the message-history paging modes. A
// non-negative add_offset pages strictly older than the anchor, skipping
// add_offset of them (entries strictly newer than the anchor are dropped). A
// negative add_offset reaches about the anchor: while add_offset+limit > 0 it
// returns a window of `limit` items centered on the anchor — the |add_offset|
// entries at/above it (the anchor itself counts on this newer side) plus the
// rest at/below — otherwise the whole page sits at/above the anchor, offset by
// the surplus (-add_offset-limit) entries closest to it. The newer side includes
// the anchor itself, exactly as history's forward mode does (message >= offset),
// so a page can overlap the previous one by that single anchor entry; clients
// merge the overlap by id. Without an anchor only the older-than-newest skip
// applies and the page is served from the top. add_offset is expected already
// bounded.
func feedPageWindow(candidates []domain.ChannelMessage, anchor feedPos, hasAnchor bool, addOffset, limit int) []domain.ChannelMessage {
	if limit <= 0 {
		return nil
	}
	if !hasAnchor {
		start := addOffset
		if start < 0 {
			start = 0
		}
		if start >= len(candidates) {
			return nil
		}
		candidates = candidates[start:]
		if len(candidates) > limit {
			candidates = candidates[:limit]
		}
		return candidates
	}
	// below is the first index strictly older than the anchor, so candidates[:below]
	// holds the newer-or-equal items and candidates[below:] the strictly older ones,
	// both newest-first.
	below := 0
	for below < len(candidates) && compareFeedPos(channelMessageFeedPos(candidates[below]), anchor) >= 0 {
		below++
	}
	newer := candidates[:below]
	older := candidates[below:]
	if addOffset >= 0 {
		if addOffset >= len(older) {
			return nil
		}
		older = older[addOffset:]
		if len(older) > limit {
			older = older[:limit]
		}
		return older
	}
	if addOffset+limit > 0 {
		// Window around the anchor: forwardLimit items just above it and
		// backwardLimit just below.
		forwardLimit := -addOffset
		if forwardLimit > limit {
			forwardLimit = limit
		}
		backwardLimit := limit + addOffset
		page := make([]domain.ChannelMessage, 0, limit)
		if from := len(newer) - forwardLimit; from < len(newer) {
			if from < 0 {
				from = 0
			}
			page = append(page, newer[from:]...)
		}
		if backwardLimit > len(older) {
			backwardLimit = len(older)
		}
		if backwardLimit > 0 {
			page = append(page, older[:backwardLimit]...)
		}
		sort.SliceStable(page, func(i, j int) bool {
			return compareFeedPos(channelMessageFeedPos(page[i]), channelMessageFeedPos(page[j])) > 0
		})
		return page
	}
	// The whole page is newer than the anchor, offset by the surplus items closest
	// to it (the history forward mode with skip = -add_offset-limit).
	skip := -addOffset - limit
	end := len(newer) - skip
	if end > len(newer) {
		end = len(newer)
	}
	if end < 0 {
		end = 0
	}
	start := end - limit
	if start < 0 {
		start = 0
	}
	if start >= end {
		return nil
	}
	return newer[start:end]
}

func (r *Router) onFeedGetFeed(ctx context.Context, req *tg.FeedGetFeedRequest) (tg.FeedFeedMessagesClass, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	limit := req.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > domain.MaxFeedLimit || req.FilterID < 0 || req.FilterID > math.MaxInt32 {
		return nil, limitInvalidErr()
	}

	settings, err := r.feedSettings(ctx, userID)
	if err != nil {
		return nil, err
	}
	// The served tab is decided up front (a cheap News-row existence check), so the
	// regular-feed source selection is only parsed and persisted while the regular
	// feed is actually served.
	servedAdded, err := r.feedServedAdded(ctx, userID, settings.OpenAdded)
	if err != nil {
		return nil, internalErr()
	}
	// The stored source selection, captured before the response echo overwrites it,
	// so the persistence change-detection compares against what is actually stored.
	storedFilterIDs := settings.FilterIDs
	storedExclude := settings.ExcludeArchive
	// The source folders for the regular feed. When FeedSourcesSettings is absent,
	// the viewer's stored selection is served (only a viewer with no stored
	// selection falls back to the legacy single filter_id, which a 237+ session is
	// served but does not adopt, so folder switching keeps working without
	// disturbing a stored multi-folder selection). When it is present, a non-empty
	// filter_ids is authoritative; an omitted filter_ids keeps the stored folders;
	// an explicitly empty/all-invalid vector serves the legacy fallback without
	// overwriting the stored folders; and exclude_archive is authoritative (its
	// absence is false, so a client can turn the exclusion off). Only a present
	// settings object that changes the selection, or a pre-237 legacy `filter_id`
	// on a viewer with no stored selection, is persisted.
	selection := []int{req.FilterID}
	excludeArchive := storedExclude
	persistSources := false
	if len(storedFilterIDs) > 0 {
		// Re-canonicalize and bound the stored ids before they drive collection:
		// the request write path caps at MaxFeedSourceFolders, but the store has no
		// cap, so a malformed or directly-written row could otherwise turn one
		// getFeed into an unbounded fan-out of dialog queries (and shrink each
		// folder's channel budget to one).
		selection = canonicalSourceFilterIDs(storedFilterIDs)
		if len(selection) > domain.MaxFeedSourceFolders {
			selection = selection[:domain.MaxFeedSourceFolders]
		}
		if len(selection) == 0 {
			// A stored row with no usable ids serves the legacy fallback rather
			// than an empty feed.
			selection = []int{req.FilterID}
		}
	}
	persistSelection := append([]int{}, selection...)
	if sourceSettings, ok := req.GetSettings(); ok && !servedAdded {
		valid := false
		if ids, ok := sourceSettings.GetFilterIDs(); ok {
			if len(ids) > domain.MaxFeedSourceFolders {
				return nil, limitInvalidErr()
			}
			// filter_ids is a 32-bit wire vector, so the store's `integer` column
			// cannot hold a value that does not fit; reject an out-of-range id
			// rather than silently truncating it on persistence. Negative ids are
			// still dropped as invalid by the canonicalizer.
			for _, id := range ids {
				if id > math.MaxInt32 {
					return nil, limitInvalidErr()
				}
			}
			canonical := canonicalSourceFilterIDs(ids)
			if len(canonical) > domain.MaxFeedSourceFolders {
				return nil, limitInvalidErr()
			}
			if len(canonical) > 0 {
				valid = true
				selection = canonical
				persistSelection = append([]int{}, canonical...)
			} else {
				// Explicit but empty/all-invalid: serve the legacy fallback and keep
				// the stored folders for persistence.
				selection = []int{req.FilterID}
			}
		}
		// A present settings object is authoritative for exclude_archive; its
		// absence is false, so the exclusion can be turned off.
		excludeArchive = sourceSettings.Flags.Has(0)
		persistSources = valid || excludeArchive != storedExclude
	} else if !servedAdded && LayerFrom(ctx) < feedAddedMinLayer {
		// A pre-237 session picks its folder with the legacy filter_id; serve that
		// folder but do not overwrite a 237 session's stored multi-folder selection.
		// Adopt the legacy id only when nothing is stored *and* it selects a non-default
		// folder: adopting a default main-folder read would pin the account's stored
		// selection to the folder an old client happened to read, making a later 237
		// session's own filter_id be ignored.
		selection = []int{req.FilterID}
		if len(storedFilterIDs) == 0 && req.FilterID != domain.DialogMainFolderID {
			persistSelection = append([]int{}, selection...)
			persistSources = true
		}
	}
	// Effective source set for collection: strip the archive folder when excluded;
	// if nothing is left the exclusion cannot be honored, so serve the legacy source
	// and persist that effective fallback.
	filterIDs := append([]int{}, selection...)
	if excludeArchive {
		filtered := make([]int, 0, len(filterIDs))
		for _, id := range filterIDs {
			if id != domain.DialogArchiveFolderID {
				filtered = append(filtered, id)
			}
		}
		if len(filtered) == 0 {
			// The exclusion removes every selected source, so it cannot be
			// honored: serve the legacy source, drop the exclusion and report the
			// served selection (the archive-only selection is gone).
			filterIDs = []int{req.FilterID}
			selection = append([]int{}, filterIDs...)
			excludeArchive = false
			if persistSources {
				persistSelection = append([]int{}, filterIDs...)
			}
		} else {
			filterIDs = filtered
		}
	}
	// Echo the viewer's source selection (the folders that are selected, before
	// the archive-strip that only affects collection) plus the exclude flag, so a
	// client that sends the returned settings back does not drop a stored folder;
	// the fallback branches above set `selection` to the source actually served, so
	// the echo never describes a source the page was not built from. The Added tab
	// has no folder source of its own: it does not advertise the stored regular
	// selection, so the returned body matches the hash (which excludes it) and a
	// notModified body carries the same settings a full page would.
	if !servedAdded {
		settings.FilterIDs = append([]int{}, selection...)
		settings.ExcludeArchive = excludeArchive
	} else {
		settings = feedHashSettings(settings, true)
	}
	hiddenIDs, err := r.feedHiddenChannelIDs(ctx, userID)
	if err != nil {
		return nil, internalErr()
	}

	// Fetch newest-first pages per channel. The per-channel page must cover the
	// request plus any cursor offset; it is bounded so a viewer following hundreds
	// of channels cannot make one getFeed unbounded. add_offset is a bounded
	// cursor offset (non-negative skips older, negative reaches newer), so clamp
	// its magnitude for this computation rather than rejecting a large value (the
	// result is capped at MaxFeedLimit anyway), which keeps it overflow-safe.
	addOffset := domain.ClampMessageHistoryAddOffset(req.AddOffset)
	fetchDepth := limit + addOffset
	if addOffset < 0 {
		// A window around the anchor also reads the newer side above the cursor.
		fetchDepth = limit - addOffset
	}
	perChannel := min(fetchDepth+1, domain.MaxFeedLimit)
	// The News "Added" feed is served only when the viewer has selected the Added
	// tab (feed.setSelectedTab(open_added)) *and* has News channels. The tab is
	// decided by the same cheap check readFeed uses for the read-watermark key, so
	// the content and the key can never disagree. Selecting Added with no News
	// channels falls back to the regular feed.
	var posts []domain.ChannelMessage
	var channelByID map[int64]domain.Channel
	var senderIDs []int64
	if servedAdded {
		newsChannels, found, err := r.feedNewsCandidateChannels(ctx, userID)
		if err != nil {
			return nil, internalErr()
		}
		if found {
			posts, channelByID, senderIDs = r.feedCollectChannelPosts(ctx, userID, newsChannels, perChannel, hiddenIDs)
		} else {
			// Rows exist but none resolve to a readable channel: serve an empty
			// Added page rather than a different source, so the served tab still
			// matches the read-watermark key.
			channelByID = map[int64]domain.Channel{}
		}
	} else {
		posts, channelByID, senderIDs = r.feedCollectPosts(ctx, userID, filterIDs, perChannel, hiddenIDs)
	}

	// The read watermark is keyed by the client's filter_id plus the tab actually
	// served, so the News "Added" tab and the regular feed keep independent read
	// markers and a fallback to the regular feed reads the regular marker.
	watermarkFilterID := feedWatermarkFilterID(req.FilterID, servedAdded)
	readState, readFound, err := r.feedReadState(ctx, userID, watermarkFilterID)
	if err != nil {
		return nil, internalErr()
	}
	maxPosition, hasMax := req.GetMaxPosition()
	minPosition, hasMin := req.GetMinPosition()
	offsetPosition, hasOffset := req.GetOffsetPosition()
	if !hasOffset && req.OffsetToMaxRead && readFound {
		offsetPosition, hasOffset = feedReadStatePosition(readState).tg(), true
	}

	// Newest first by (date, channel, id), de-duplicated by (channel, id).
	sort.SliceStable(posts, func(i, j int) bool {
		return compareFeedPos(channelMessageFeedPos(posts[i]), channelMessageFeedPos(posts[j])) > 0
	})

	candidates := make([]domain.ChannelMessage, 0, len(posts))
	seen := make(map[feedPos]struct{}, len(posts))
	for _, post := range posts {
		pos := channelMessageFeedPos(post)
		if _, dup := seen[pos]; dup {
			continue
		}
		if post.ChannelID != 0 {
			if _, hidden := hiddenIDs[post.ChannelID]; hidden {
				continue
			}
		}
		seen[pos] = struct{}{}
		if hasMax && compareFeedPos(pos, feedPosFromTL(maxPosition)) >= 0 {
			continue
		}
		if hasMin && compareFeedPos(pos, feedPosFromTL(minPosition)) < 0 {
			continue
		}
		candidates = append(candidates, post)
	}
	pageAnchor := feedPos{}
	if hasOffset {
		pageAnchor = feedPosFromTL(offsetPosition)
	}
	candidates = feedPageWindow(candidates, pageAnchor, hasOffset, addOffset, limit)

	// Persist the requested source selection now that every fallible read has
	// succeeded, so a getFeed that failed earlier did not mutate stored state;
	// never while the Added tab is served. A legacy `filter_id` is adopted only by
	// the pre-237 branch above (persistSources) or by a settings-bearing request; a
	// 237+ session stores a selection solely through FeedSourcesSettings, so a
	// settings-less read is served but never adopted, letting the session switch
	// folders on a later call. Best-effort: a transient write failure is logged and
	// the page is still returned.
	if !servedAdded && persistSources && r.deps.Feed != nil && (storedExclude != excludeArchive || !equalSourceFilterIDs(storedFilterIDs, persistSelection)) {
		if err := r.deps.Feed.SetFeedSources(ctx, userID, persistSelection, excludeArchive); err != nil {
			r.log.Warn("persist feed sources failed",
				zap.Int64("user_id", userID), zap.Error(err))
		}
	}

	positions := make([]feedPos, 0, len(candidates))
	messages := make([]tg.MessageClass, 0, len(candidates))
	for _, post := range candidates {
		positions = append(positions, channelMessageFeedPos(post))
		if item := tgChannelMessage(userID, post); item != nil {
			messages = append(messages, item)
		}
	}

	readFeedPos := feedPos{}
	if readFound {
		readFeedPos = feedReadStatePosition(readState)
	}
	// The effective source set only selects the regular feed's content, so it is
	// hashed only when the regular feed is served; on the Added tab the source
	// selection is neither used nor persisted. The stored regular selection
	// (filter_ids/exclude_archive) is likewise excluded from the Added-tab hash, so
	// changing it from another session does not invalidate a cached Added page.
	hashSource := filterIDs
	if servedAdded {
		hashSource = nil
	}
	// The chats vector is built from channelByID (candidate channels after the
	// hidden filter / the Added channels), so hash its sorted ids: hiding a channel
	// with no posts in the page still changes chats without changing positions.
	hashChats := make([]int64, 0, len(channelByID))
	for id := range channelByID {
		hashChats = append(hashChats, id)
	}
	sort.Slice(hashChats, func(i, j int) bool { return hashChats[i] < hashChats[j] })
	hash := feedResponseHash(watermarkFilterID, positions, readFeedPos, readFound, feedHashSettings(settings, servedAdded), hashSource, hashChats)
	tgSettings := *tgFeedSettingsFromStore(settings)
	if req.Hash != 0 && req.Hash == hash {
		return &tg.FeedFeedMessagesNotModified{Settings: tgSettings}, nil
	}

	chats := tgChannels(userID, sortedChannels(channelByID))
	users := r.feedUsers(ctx, userID, senderIDs)
	out := &tg.FeedFeedMessages{
		Settings: tgSettings,
		Messages: messages,
		Chats:    chats,
		Users:    users,
	}
	if len(positions) > 0 {
		out.SetMaxPosition(positions[0].tg())
		out.SetMinPosition(positions[len(positions)-1].tg())
	}
	if readFound && readFeedPos.valid() {
		out.SetReadMaxPosition(readFeedPos.tg())
	}
	return out, nil
}

func (r *Router) onFeedReadFeed(ctx context.Context, req *tg.FeedReadFeedRequest) (tg.UpdatesClass, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	peer, ok := domainPeerFromTLPeer(req.MaxPosition.Peer)
	if !ok || req.MaxPosition.ID < 0 {
		return nil, inputRequestInvalidErr()
	}
	// Match getFeed's filter_id validation: a negative id would otherwise map to
	// an unreachable (or, under the Added tab, the regular feed's) watermark key,
	// and an id above math.MaxInt32 could not round-trip through the stored
	// `integer` key.
	if req.FilterID < 0 || req.FilterID > math.MaxInt32 {
		return nil, limitInvalidErr()
	}
	servedAdded := false
	if r.deps.Feed != nil {
		// Write under the tab actually served so the Added tab and the regular
		// feed keep independent read markers, and a getFeed that fell back to the
		// regular feed (Added selected but no resolvable News channels) writes the
		// regular marker. A settings failure must surface rather than silently
		// writing the wrong tab's watermark.
		settings, err := r.feedSettings(ctx, userID)
		if err != nil {
			return nil, err
		}
		servedAdded, err = r.feedServedAdded(ctx, userID, settings.OpenAdded)
		if err != nil {
			return nil, internalErr()
		}
		watermarkFilterID := feedWatermarkFilterID(req.FilterID, servedAdded)
		if err := r.deps.Feed.SetFeedReadState(ctx, store.FeedReadState{
			UserID:   userID,
			FilterID: watermarkFilterID,
			Date:     req.MaxPosition.Date,
			Peer:     peer,
			MsgID:    req.MaxPosition.ID,
		}); err != nil {
			return nil, internalErr()
		}
	}
	if servedAdded {
		// The Added tab's read marker is server-internal (a negative filter_id key)
		// and is not representable as a client filter_id. Emitting updateReadFeed
		// with req.FilterID would advance the client's regular-feed read state to a
		// position the server never recorded for the regular feed, so suppress it.
		// The marker still backs a later Added-tab offset_to_max_read, and its
		// position is surfaced to the client by feed.getFeed's read_max_position
		// (set from the same tab-aware marker), so the News unread badge clears on
		// the next getFeed rather than from this update.
		return &tg.Updates{Date: int(r.clock.Now().Unix())}, nil
	}
	return &tg.Updates{
		Updates: []tg.UpdateClass{&tg.UpdateReadFeed{
			FilterID:    req.FilterID,
			MaxPosition: req.MaxPosition,
		}},
		Date: int(r.clock.Now().Unix()),
	}, nil
}

func (r *Router) onFeedGetForYou(ctx context.Context, req *tg.FeedGetForYouRequest) (*tg.FeedForYouFeed, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	limit := req.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > domain.MaxForYouItems {
		return nil, limitInvalidErr()
	}
	query := ""
	if value, ok := req.GetQuery(); ok {
		query = strings.ToLower(strings.TrimSpace(value))
	}
	if utf8.RuneCountInString(query) > domain.MaxFeedEventStringLength {
		return nil, limitInvalidErr()
	}

	// Layer 235 feedItemInterestCategories: prompt the viewer to pick interest
	// categories at the top of For-You until they have selected any. A
	// query-filtered request is a targeted search and carries no prompt. The
	// prompt counts against the item limit, so one post slot is reserved.
	promptInterest := false
	if query == "" && r.deps.Feed != nil {
		selected, err := r.deps.Feed.GetFeedInterestCategories(ctx, userID)
		if err != nil {
			// Best-effort: the prompt is decorative relative to the posts, so a
			// store read failure is logged and the page is served without it
			// rather than taking the whole For-You feed down.
			r.log.Warn("load for-you interest categories failed",
				zap.Int64("user_id", userID), zap.Error(err))
		} else if len(selected) == 0 {
			promptInterest = true
		}
	}
	fetchLimit := limit
	if promptInterest {
		fetchLimit = limit - 1
	}

	var posts []domain.ChannelMessage
	var channelByID map[int64]domain.Channel
	if fetchLimit > 0 {
		hiddenIDs, err := r.feedHiddenChannelIDs(ctx, userID)
		if err != nil {
			return nil, internalErr()
		}
		posts, channelByID, _ = r.feedForYouPosts(ctx, userID, fetchLimit, query, hiddenIDs)
	} else {
		// The prompt alone fills the page; skip the per-channel history reads.
		channelByID = map[int64]domain.Channel{}
	}
	// Group same-channel posts into one item even when other channels interleave
	// them: the posts are date-sorted, so same-channel items are not necessarily
	// adjacent.
	grouped := make(map[int64][]domain.ChannelMessage)
	order := make([]int64, 0, len(channelByID))
	for _, post := range posts {
		if _, seen := grouped[post.ChannelID]; !seen {
			order = append(order, post.ChannelID)
		}
		grouped[post.ChannelID] = append(grouped[post.ChannelID], post)
	}
	items := make([]tg.FeedItemClass, 0, len(order))
	itemChannels := make([]int64, 0, len(order))
	// Senders of messages actually converted into items, per channel, so the users
	// vector never carries metadata for a post that was dropped (e.g. unsupported
	// media where tgChannelMessage returns nil).
	sendersByChannel := make(map[int64]map[int64]struct{})
	recordSender := func(channelID, sender int64) {
		if sender == 0 {
			return
		}
		if sendersByChannel[channelID] == nil {
			sendersByChannel[channelID] = make(map[int64]struct{})
		}
		sendersByChannel[channelID][sender] = struct{}{}
	}
	for _, channelID := range order {
		group := grouped[channelID]
		if len(group) == 1 {
			if message := tgChannelMessage(userID, group[0]); message != nil {
				items = append(items, &tg.FeedItemMessage{Message: message})
				itemChannels = append(itemChannels, channelID)
				recordSender(channelID, group[0].SenderUserID)
			}
			continue
		}
		messages := make([]tg.MessageClass, 0, len(group))
		for _, post := range group {
			if message := tgChannelMessage(userID, post); message != nil {
				messages = append(messages, message)
				recordSender(channelID, post.SenderUserID)
			}
		}
		switch {
		case len(messages) == 1:
			items = append(items, &tg.FeedItemMessage{Message: messages[0]})
			itemChannels = append(itemChannels, channelID)
		case len(messages) > 1:
			items = append(items, &tg.FeedItemMessageGroup{Messages: messages})
			itemChannels = append(itemChannels, channelID)
		}
	}

	// Layer 235 feedItemInterestCategories: the prompt is prepended, and the item
	// list is capped to the caller's limit. The chats/users are then narrowed to
	// the channels/senders the retained items actually reference, so the response
	// does not carry metadata for content it did not return.
	itemLimit := limit
	if promptInterest {
		itemLimit = limit - 1
	}
	if itemLimit < 0 {
		itemLimit = 0
	}
	if len(items) > itemLimit {
		items = items[:itemLimit]
		itemChannels = itemChannels[:itemLimit]
	}
	retainedIDs := make(map[int64]struct{}, len(itemChannels))
	retainedByID := make(map[int64]domain.Channel, len(itemChannels))
	for _, id := range itemChannels {
		retainedIDs[id] = struct{}{}
		if channel, ok := channelByID[id]; ok {
			retainedByID[id] = channel
		}
	}
	retainedSenders := make(map[int64]struct{})
	for id := range retainedIDs {
		for sender := range sendersByChannel[id] {
			retainedSenders[sender] = struct{}{}
		}
	}
	if promptInterest {
		items = append([]tg.FeedItemClass{&tg.FeedItemInterestCategories{}}, items...)
	}

	out := &tg.FeedForYouFeed{
		Items: items,
		Chats: tgChannels(userID, sortedChannels(retainedByID)),
		Users: r.feedUsers(ctx, userID, keysSorted(retainedSenders)),
	}
	if len(posts) > 0 && len(itemChannels) > 0 {
		// Attribute the recommendation to the channels actually returned.
		firstRetainedID := 0
		for _, post := range posts {
			if _, ok := retainedIDs[post.ChannelID]; ok {
				firstRetainedID = post.ID
				break
			}
		}
		out.SetRecommendationID(feedRecommendationID(userID, itemChannels, firstRetainedID))
	}
	return out, nil
}

func (r *Router) onFeedGetInterestCategories(ctx context.Context, req *tg.FeedGetInterestCategoriesRequest) (tg.FeedInterestCategoriesClass, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	selected := []int{}
	if r.deps.Feed != nil {
		stored, err := r.deps.Feed.GetFeedInterestCategories(ctx, userID)
		if err != nil {
			return nil, internalErr()
		}
		selected = canonicalCategoryIDs(stored)
	}
	if req.Hash != 0 && req.Hash == feedInterestCategoriesHash(selected) {
		return &tg.FeedInterestCategoriesNotModified{}, nil
	}
	categories := make([]tg.FeedInterestCategory, 0, len(feedInterestCatalog))
	for _, def := range feedInterestCatalog {
		category := tg.FeedInterestCategory{ID: def.ID, Title: def.Title}
		if def.Emoji != "" {
			category.SetEmoji(def.Emoji)
		}
		if def.EmojiDocumentID != 0 {
			category.SetEmojiDocumentID(def.EmojiDocumentID)
		}
		categories = append(categories, category)
	}
	return &tg.FeedInterestCategories{Categories: categories, Selected: selected}, nil
}

func (r *Router) onFeedSetInterestCategories(ctx context.Context, req *tg.FeedSetInterestCategoriesRequest) (bool, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return false, internalErr()
	}
	if len(req.CategoryIDs) > domain.MaxFeedInterestCategories {
		return false, limitInvalidErr()
	}
	for _, id := range req.CategoryIDs {
		if !knownInterestCategory(id) {
			return false, tgerr.New(400, "CATEGORY_INVALID")
		}
	}
	ids := canonicalCategoryIDs(req.CategoryIDs)
	if r.deps.Feed == nil {
		return false, internalErr()
	}
	if err := r.deps.Feed.SetFeedInterestCategories(ctx, userID, ids); err != nil {
		return false, internalErr()
	}
	return true, nil
}

func (r *Router) onFeedLikePost(ctx context.Context, req *tg.FeedLikePostRequest) (bool, error) {
	return r.setFeedPostFeedback(ctx, req.Peer, req.MsgID, store.FeedFeedbackLike)
}

func (r *Router) onFeedDislikePost(ctx context.Context, req *tg.FeedDislikePostRequest) (bool, error) {
	return r.setFeedPostFeedback(ctx, req.Peer, req.MsgID, store.FeedFeedbackDislike)
}

func (r *Router) setFeedPostFeedback(ctx context.Context, peer tg.InputPeerClass, msgID int, kind store.FeedPostFeedbackKind) (bool, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return false, internalErr()
	}
	if msgID <= 0 || msgID > domain.MaxMessageBoxID {
		return false, messageIDInvalidErr()
	}
	target, err := r.checkedDomainPeerFromInputPeer(ctx, userID, peer)
	if err != nil {
		return false, err
	}
	if r.deps.Feed == nil {
		return false, internalErr()
	}
	if err := r.deps.Feed.SetFeedPostFeedback(ctx, userID, target, msgID, kind); err != nil {
		return false, internalErr()
	}
	return true, nil
}

// feedEventTelemetry is the bounded JSON body persisted for one reported feed
// event. It stays a projection of InputFeedEvent, never the raw input.
type feedEventTelemetry struct {
	PeerType           string `json:"peer_type,omitempty"`
	PeerID             int64  `json:"peer_id,omitempty"`
	MsgID              int    `json:"msg_id"`
	Action             string `json:"action,omitempty"`
	Surface            string `json:"surface,omitempty"`
	RecommendationID   int64  `json:"recommendation_id,omitempty"`
	RecommendationRank int    `json:"recommendation_rank,omitempty"`
	RecommendationRole string `json:"recommendation_role,omitempty"`
	Kind               string `json:"kind,omitempty"`
	DurationMs         int    `json:"duration_ms,omitempty"`
	EventTime          int    `json:"event_time,omitempty"`
	RandomID           int64  `json:"random_id,omitempty"`
}

func (r *Router) onMessagesReportFeedEvents(ctx context.Context, req *tg.MessagesReportFeedEventsRequest) (bool, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return false, internalErr()
	}
	if len(req.Events) == 0 || len(req.Events) > domain.MaxFeedEvents {
		return false, limitInvalidErr()
	}
	events := make([]feedEventTelemetry, 0, len(req.Events))
	subjects := make(map[int64]struct{}, len(req.Events))
	telemetryPeer := domain.Peer{}
	for index, event := range req.Events {
		if event.MsgID <= 0 || event.MsgID > domain.MaxMessageBoxID {
			return false, messageIDInvalidErr()
		}
		peer, err := r.checkedDomainPeerFromInputPeer(ctx, userID, event.Peer)
		if err != nil {
			return false, err
		}
		if index == 0 {
			// The telemetry row carries one peer; the remaining events keep
			// their own peer inside the bounded JSON payload.
			telemetryPeer = peer
		}
		if !validFeedEventString(event.Action) || !validFeedEventString(event.Surface) {
			return false, limitInvalidErr()
		}
		recommendationID, _ := event.GetRecommendationID()
		recommendationRank, _ := event.GetRecommendationRank()
		recommendationRole, _ := event.GetRecommendationRole()
		kind, _ := event.GetKind()
		durationMs, _ := event.GetDurationMs()
		eventTime, _ := event.GetEventTime()
		randomID, _ := event.GetRandomID()
		if !validFeedEventString(recommendationRole) || !validFeedEventString(kind) ||
			recommendationRank < 0 || durationMs < 0 || eventTime < 0 {
			return false, limitInvalidErr()
		}
		events = append(events, feedEventTelemetry{
			PeerType:           string(peer.Type),
			PeerID:             peer.ID,
			MsgID:              event.MsgID,
			Action:             event.Action,
			Surface:            event.Surface,
			RecommendationID:   recommendationID,
			RecommendationRank: recommendationRank,
			RecommendationRole: recommendationRole,
			Kind:               kind,
			DurationMs:         durationMs,
			EventTime:          eventTime,
			RandomID:           randomID,
		})
		subjects[int64(event.MsgID)] = struct{}{}
	}
	if r.deps.ClientTelemetry == nil {
		// No telemetry sink configured: accept the report idempotently.
		return true, nil
	}
	subjectIDs := make([]int64, 0, len(subjects))
	for id := range subjects {
		subjectIDs = append(subjectIDs, id)
	}
	sort.Slice(subjectIDs, func(i, j int) bool { return subjectIDs[i] < subjectIDs[j] })
	if _, _, err := r.deps.ClientTelemetry.Record(
		ctx, userID, domain.ClientTelemetryReadMetrics, telemetryPeer,
		subjectIDs,
		struct {
			Events []feedEventTelemetry `json:"events"`
		}{Events: events},
		r.clock.Now(),
	); err != nil {
		return false, clientTelemetryError(err)
	}
	return true, nil
}

func validFeedEventString(value string) bool {
	return utf8.ValidString(value) && utf8.RuneCountInString(value) <= domain.MaxFeedEventStringLength
}

// feedReadState loads the viewer's read watermark for a filter.
func (r *Router) feedReadState(ctx context.Context, userID int64, filterID int) (store.FeedReadState, bool, error) {
	if r.deps.Feed == nil {
		return store.FeedReadState{}, false, nil
	}
	return r.deps.Feed.GetFeedReadState(ctx, userID, filterID)
}

// feedWatermarkFilterID derives the stored read-watermark key for a tab. The Added
// tab is served when settings.OpenAdded is set, so it uses a distinct (negative)
// key to keep its unread marker independent of the regular feed.
func feedWatermarkFilterID(filterID int, openAdded bool) int {
	if openAdded {
		return -1 - filterID
	}
	return filterID
}

// feedAddedMinLayer is the first client layer that carries the News "Added" tab
// (feed.setSelectedTab/feedSettings). A pre-237 session on an account whose other
// session selected the Added tab must still be served the regular feed and use
// the regular read marker.
const feedAddedMinLayer = 237

// feedServedAdded reports whether the Added (News) tab is servable for this
// session: it advertised at least the Layer 237 surface, the viewer selected it,
// and has at least one News channel. It is a cheap existence check (no channel
// projection) so neither a page read nor a read-receipt resolves the channels;
// the per-user News rows are removed when a channel is left/deleted, so existence
// tracks servability. Both feed.getFeed's tab/content decision and the
// read-watermark key derive from this same check, so they cannot disagree.
func (r *Router) feedServedAdded(ctx context.Context, userID int64, openAdded bool) (bool, error) {
	if !openAdded || LayerFrom(ctx) < feedAddedMinLayer || r.deps.Feed == nil {
		return false, nil
	}
	entries, err := r.deps.Feed.ListFeedNewsChannels(ctx, userID, 1)
	if err != nil {
		r.log.Warn("load feed news channels failed", zap.Int64("user_id", userID), zap.Error(err))
		return false, err
	}
	return len(entries) > 0, nil
}

// equalSourceFilterIDs reports whether two canonical source-folder lists match.
func equalSourceFilterIDs(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func feedReadStatePosition(s store.FeedReadState) feedPos {
	return feedPos{date: s.Date, peerType: s.Peer.Type, peerID: s.Peer.ID, id: s.MsgID}
}

// feedCollectPosts reads the newest posts of the viewer's joined channels for
// one or more source folders. Errors of a single channel are skipped so a
// transient failure does not blank the whole feed. The MaxFeedChannels bound is
// distributed per source folder so every selected source contributes instead of
// later folders being silently dropped.
func (r *Router) feedCollectPosts(ctx context.Context, userID int64, filterIDs []int, perChannel int, hiddenIDs map[int64]struct{}) ([]domain.ChannelMessage, map[int64]domain.Channel, []int64) {
	channels := make([]domain.Channel, 0)
	seenChannel := make(map[int64]struct{})
	perFolder := domain.MaxFeedChannels
	if len(filterIDs) > 1 {
		perFolder = domain.MaxFeedChannels / len(filterIDs)
		if perFolder < 1 {
			perFolder = 1
		}
	}
	for _, filterID := range filterIDs {
		taken := 0
		for _, channel := range r.feedCandidateChannels(ctx, userID, filterID) {
			if taken >= perFolder {
				break
			}
			// Drop hidden channels before their history is read, so a viewer who
			// hid many channels does not pay one GetHistory per hidden channel.
			if _, hidden := hiddenIDs[channel.ID]; hidden {
				continue
			}
			if _, dup := seenChannel[channel.ID]; dup {
				continue
			}
			seenChannel[channel.ID] = struct{}{}
			channels = append(channels, channel)
			taken++
			if len(channels) >= domain.MaxFeedChannels {
				break
			}
		}
		if len(channels) >= domain.MaxFeedChannels {
			break
		}
	}
	return r.feedCollectChannelPosts(ctx, userID, channels, perChannel, hiddenIDs)
}

// feedCollectChannelPosts reads the newest posts of the given channels. Errors of
// a single channel are skipped so a transient failure does not blank the feed.
// Hidden channels are skipped before their history is read.
func (r *Router) feedCollectChannelPosts(ctx context.Context, userID int64, channels []domain.Channel, perChannel int, hiddenIDs map[int64]struct{}) ([]domain.ChannelMessage, map[int64]domain.Channel, []int64) {
	posts := make([]domain.ChannelMessage, 0, len(channels)*perChannel)
	channelByID := make(map[int64]domain.Channel, len(channels))
	senderIDs := make(map[int64]struct{})
	if r.deps.Channels == nil {
		return posts, channelByID, nil
	}
	for _, channel := range channels {
		if _, hidden := hiddenIDs[channel.ID]; hidden {
			continue
		}
		channelByID[channel.ID] = channel
		history, err := r.deps.Channels.GetHistory(ctx, userID, domain.ChannelHistoryFilter{
			ChannelID: channel.ID,
			Limit:     perChannel,
		})
		if err != nil {
			continue
		}
		if history.Channel.ID != 0 {
			if _, hidden := hiddenIDs[history.Channel.ID]; !hidden {
				channelByID[history.Channel.ID] = history.Channel
			}
		}
		for _, extra := range history.Channels {
			if extra.ID == 0 {
				continue
			}
			// A referenced/linked channel the viewer hid must not have its metadata
			// surfaced (and hashed) either.
			if _, hidden := hiddenIDs[extra.ID]; hidden {
				continue
			}
			channelByID[extra.ID] = extra
		}
		for _, post := range history.Messages {
			// The feed surface lists posts, not the channel's service log
			// (create/join/title messages and other actions).
			if post.Deleted || post.Action != nil {
				continue
			}
			posts = append(posts, post)
			if post.SenderUserID != 0 {
				senderIDs[post.SenderUserID] = struct{}{}
			}
		}
	}
	return posts, channelByID, keysSorted(senderIDs)
}

// feedNewsCandidateChannels resolves the viewer's News "Added" channels (the ones
// added via channels.joinChannel for_news). found=false means the viewer has
// added none, and the caller falls back to the joined-channel feed.
func (r *Router) feedNewsCandidateChannels(ctx context.Context, userID int64) ([]domain.Channel, bool, error) {
	if r.deps.Feed == nil {
		return nil, false, nil
	}
	entries, err := r.deps.Feed.ListFeedNewsChannels(ctx, userID, domain.MaxFeedChannels)
	if err != nil {
		return nil, false, err
	}
	if len(entries) == 0 {
		return nil, false, nil
	}
	if r.deps.Channels == nil {
		return nil, false, nil
	}
	ids := make([]int64, 0, len(entries))
	seen := make(map[int64]struct{}, len(entries))
	for _, entry := range entries {
		if entry.ChannelID == 0 {
			continue
		}
		if _, dup := seen[entry.ChannelID]; dup {
			continue
		}
		seen[entry.ChannelID] = struct{}{}
		ids = append(ids, entry.ChannelID)
		if len(ids) >= domain.MaxFeedChannels {
			break
		}
	}
	if len(ids) == 0 {
		return nil, false, nil
	}
	views, err := r.deps.Channels.GetChannels(ctx, userID, ids)
	if err != nil {
		return nil, false, err
	}
	channels := make([]domain.Channel, 0, len(views))
	for _, view := range views {
		// Skip channels the viewer can no longer read: a deleted channel or one
		// they were kicked/banned from (GetChannels returns a forbidden view).
		if view.Channel.ID == 0 || view.Channel.Deleted || view.Forbidden {
			continue
		}
		channels = append(channels, view.Channel)
	}
	if len(channels) == 0 {
		return nil, false, nil
	}
	return channels, true, nil
}

// feedCandidateChannels lists the channels the viewer is a member of, optionally
// constrained to one dialog folder (filter_id).
func (r *Router) feedCandidateChannels(ctx context.Context, userID int64, filterID int) []domain.Channel {
	if r.deps.Dialogs == nil {
		return nil
	}
	filter := domain.DialogFilter{Limit: domain.MaxFeedChannels}
	if filterID != domain.DialogMainFolderID {
		filter.HasFolderID = true
		filter.FolderID = filterID
	}
	list, err := r.deps.Dialogs.GetDialogs(ctx, userID, filter)
	if err != nil {
		return nil
	}
	out := make([]domain.Channel, 0, len(list.Channels))
	for _, channel := range list.Channels {
		if channel.ID == 0 || channel.Deleted {
			continue
		}
		out = append(out, channel)
		if len(out) >= domain.MaxFeedChannels {
			break
		}
	}
	return out
}

// feedForYouPosts recommends recent posts from public broadcast channels,
// optionally filtered by a body substring. When no public channel recommendation
// is available it falls back to the viewer's own channels so the surface stays
// useful on a small server.
func (r *Router) feedForYouPosts(ctx context.Context, userID int64, limit int, query string, hiddenIDs map[int64]struct{}) ([]domain.ChannelMessage, map[int64]domain.Channel, []int64) {
	if r.deps.Channels == nil {
		return nil, map[int64]domain.Channel{}, nil
	}
	channels := make([]domain.Channel, 0, domain.MaxForYouChannels)
	usedRecommendations := false
	if recommendations, err := r.deps.Channels.ChannelRecommendations(ctx, userID, domain.ChannelRecommendationsRequest{
		UserID: userID,
		Limit:  domain.MaxForYouChannels,
	}); err == nil {
		for _, channel := range recommendations.Channels {
			if channel.ID == 0 || channel.Deleted {
				continue
			}
			channels = append(channels, channel)
		}
	}
	if len(channels) > 0 {
		usedRecommendations = true
	} else {
		channels = r.feedCandidateChannels(ctx, userID, domain.DialogMainFolderID)
	}
	// Drop channels the viewer hid from the feed, before their history is read and
	// before they enter the chats vector, so For-You honors setChannelHidden.
	dropHidden := func(list []domain.Channel) []domain.Channel {
		if len(hiddenIDs) == 0 {
			return list
		}
		visible := list[:0]
		for _, channel := range list {
			if _, hidden := hiddenIDs[channel.ID]; hidden {
				continue
			}
			visible = append(visible, channel)
		}
		return visible
	}
	channels = dropHidden(channels)
	// If every recommendation was hidden, fall back to the viewer's own channels so
	// the surface stays useful instead of serving an empty page.
	if len(channels) == 0 && usedRecommendations {
		channels = dropHidden(r.feedCandidateChannels(ctx, userID, domain.DialogMainFolderID))
	}

	posts := make([]domain.ChannelMessage, 0, len(channels)*3)
	channelByID := make(map[int64]domain.Channel, len(channels))
	senderIDs := make(map[int64]struct{})
	for _, channel := range channels {
		channelByID[channel.ID] = channel
	}
	perChannel := min(limit, 5)
	if perChannel < 1 {
		perChannel = 1
	}
	for _, channel := range channels {
		history, err := r.deps.Channels.GetHistory(ctx, userID, domain.ChannelHistoryFilter{
			ChannelID: channel.ID,
			Limit:     perChannel,
		})
		if err != nil {
			continue
		}
		if history.Channel.ID != 0 {
			if _, hidden := hiddenIDs[history.Channel.ID]; !hidden {
				channelByID[history.Channel.ID] = history.Channel
			}
		}
		for _, post := range history.Messages {
			if post.Deleted || post.Action != nil || strings.TrimSpace(post.Body) == "" {
				continue
			}
			if query != "" && !strings.Contains(strings.ToLower(post.Body), query) {
				continue
			}
			posts = append(posts, post)
			if post.SenderUserID != 0 {
				senderIDs[post.SenderUserID] = struct{}{}
			}
		}
	}
	sort.SliceStable(posts, func(i, j int) bool {
		return compareFeedPos(channelMessageFeedPos(posts[i]), channelMessageFeedPos(posts[j])) > 0
	})
	if len(posts) > limit {
		posts = posts[:limit]
	}
	return posts, channelByID, keysSorted(senderIDs)
}

func (r *Router) feedUsers(ctx context.Context, userID int64, ids []int64) []tg.UserClass {
	if len(ids) == 0 || r.deps.Users == nil {
		return []tg.UserClass{}
	}
	users, err := r.deps.Users.ByIDs(ctx, userID, ids)
	if err != nil {
		return []tg.UserClass{}
	}
	return tgUsersForViewer(userID, users)
}

func sortedChannels(channelByID map[int64]domain.Channel) []domain.Channel {
	out := make([]domain.Channel, 0, len(channelByID))
	for _, channel := range channelByID {
		out = append(out, channel)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func keysSorted(values map[int64]struct{}) []int64 {
	out := make([]int64, 0, len(values))
	for id := range values {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// feedHashSettings selects the settings fields that participate in the response
// hash. On the Added tab the regular source selection (filter_ids/exclude_archive)
// is neither used nor served as the tab's source, so it is excluded from the hash;
// the other settings fields (open_added/expanded_view/For-You) are retained.
func feedHashSettings(settings store.FeedSettings, added bool) store.FeedSettings {
	if !added {
		return settings
	}
	settings.FilterIDs = nil
	settings.ExcludeArchive = false
	return settings
}

// feedResponseHash is the stable content hash used for the feedMessagesNotModified
// short-circuit. It covers the page positions, the read watermark, the returned
// settings and the effective source filter set, so a client that already holds
// this exact page is not re-sent it and two requests over different sources
// cannot answer notModified for each other.
func feedResponseHash(filterID int, positions []feedPos, read feedPos, readSet bool, settings store.FeedSettings, sourceFilterIDs []int, chatChannelIDs []int64) int64 {
	h := fnv.New64a()
	var buf [8]byte
	writeInt := func(value int64) {
		binary.LittleEndian.PutUint64(buf[:], uint64(value))
		_, _ = h.Write(buf[:])
	}
	// Strings and vectors are length-prefixed so the framing is unambiguous for
	// arbitrary values: a terminator sentinel would collide with an id or a peer
	// type that happens to equal it.
	writeString := func(value string) {
		writeInt(int64(len(value)))
		_, _ = h.Write([]byte(value))
	}
	writeInts := func(values []int) {
		writeInt(int64(len(values)))
		for _, value := range values {
			writeInt(int64(value))
		}
	}
	writeInt64s := func(values []int64) {
		writeInt(int64(len(values)))
		for _, value := range values {
			writeInt(value)
		}
	}
	writeInt(int64(filterID))
	// The required settings field is part of the returned page, so a settings
	// change must invalidate a cached (hash-matching) response.
	writeInt(boolInt(settings.ExcludeArchive))
	writeInt(boolInt(settings.OpenAdded))
	writeInt(boolInt(settings.ExpandedView))
	writeInts(settings.FilterIDs)
	// The For-You translation preferences are returned in settings too, so they are
	// hashed to invalidate a cached page when another session changes them.
	writeString(settings.ForYouTranslateToLang)
	writeInt(int64(len(settings.ForYouDoNotTranslateLangs)))
	for _, lang := range settings.ForYouDoNotTranslateLangs {
		writeString(lang)
	}
	// The effective source set (from FeedSourcesSettings.filter_ids, or the
	// legacy filter_id) also selects the content, so hash it too.
	writeInts(sourceFilterIDs)
	if readSet {
		writeInt(1)
		writeInt(int64(read.date))
		writeString(string(read.peerType))
		writeInt(read.peerID)
		writeInt(int64(read.id))
	} else {
		writeInt(0)
	}
	writeInt(int64(len(positions)))
	for _, position := range positions {
		writeInt(int64(position.date))
		writeString(string(position.peerType))
		writeInt(position.peerID)
		writeInt(int64(position.id))
	}
	// The chats vector is part of the page, so its channel ids are hashed too.
	writeInt64s(chatChannelIDs)
	return int64(h.Sum64())
}

// feedInterestCategoryDef is one server-defined interest category.
type feedInterestCategoryDef struct {
	ID              int
	Title           string
	Emoji           string
	EmojiDocumentID int64
}

// feedInterestCatalog is the static server-defined interest category catalog.
var feedInterestCatalog = []feedInterestCategoryDef{
	{ID: 1, Title: "News", Emoji: "📰"},
	{ID: 2, Title: "Technology", Emoji: "💻"},
	{ID: 3, Title: "Sports", Emoji: "⚽"},
	{ID: 4, Title: "Entertainment", Emoji: "🎬"},
	{ID: 5, Title: "Music", Emoji: "🎵"},
	{ID: 6, Title: "Art", Emoji: "🎨"},
	{ID: 7, Title: "Science", Emoji: "🔬"},
	{ID: 8, Title: "Travel", Emoji: "✈️"},
}

func knownInterestCategory(id int) bool {
	for _, def := range feedInterestCatalog {
		if def.ID == id {
			return true
		}
	}
	return false
}

// canonicalCategoryIDs de-duplicates and sorts selected category ids.
func canonicalCategoryIDs(ids []int) []int {
	seen := make(map[int]struct{}, len(ids))
	out := make([]int, 0, len(ids))
	for _, id := range ids {
		if !knownInterestCategory(id) {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	sort.Ints(out)
	return out
}

func feedInterestCategoriesHash(selected []int) int64 {
	h := fnv.New64a()
	for _, def := range feedInterestCatalog {
		fmt.Fprintf(h, "%d|%s|%s|%d\n", def.ID, def.Title, def.Emoji, def.EmojiDocumentID)
	}
	for _, id := range selected {
		fmt.Fprintf(h, "s%d\n", id)
	}
	return int64(h.Sum64())
}

// feedHiddenChannelIDs returns the viewer's hidden-from-feed channel ids. A nil
// store means nothing is hidden. A store error is returned so a transient
// failure cannot silently un-hide channels the viewer hid.
func (r *Router) feedHiddenChannelIDs(ctx context.Context, userID int64) (map[int64]struct{}, error) {
	if r.deps.Feed == nil {
		return nil, nil
	}
	entries, err := r.deps.Feed.ListFeedHiddenChannels(ctx, userID, domain.MaxFeedChannels)
	if err != nil {
		r.log.Warn("load feed hidden channels failed", zap.Int64("user_id", userID), zap.Error(err))
		return nil, err
	}
	if len(entries) == 0 {
		return nil, nil
	}
	out := make(map[int64]struct{}, len(entries))
	for _, entry := range entries {
		if entry.Peer.Type == domain.PeerTypeChannel && entry.Peer.ID != 0 {
			out[entry.Peer.ID] = struct{}{}
		}
	}
	return out, nil
}

// canonicalSourceFilterIDs de-duplicates and sorts the FeedSourcesSettings filter
// ids, dropping negatives. The main folder (0) is a valid source.
func canonicalSourceFilterIDs(ids []int) []int {
	seen := make(map[int]struct{}, len(ids))
	out := make([]int, 0, len(ids))
	for _, id := range ids {
		if id < 0 {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	sort.Ints(out)
	return out
}

func boolInt(value bool) int64 {
	if value {
		return 1
	}
	return 0
}

// feedRecommendationID builds a stable, non-zero recommendation id for one
// For-You response, recorded by messages.reportFeedEvents attribution.
func feedRecommendationID(userID int64, channelIDs []int64, firstMsgID int) int64 {
	h := fnv.New64a()
	fmt.Fprintf(h, "foryou|%d|%v|%d", userID, channelIDs, firstMsgID)
	id := int64(h.Sum64() & math.MaxInt64)
	if id == 0 {
		id = 1
	}
	return id
}
