package rpc

import (
	"context"
	"errors"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tlprofile"
	"go.uber.org/zap"

	"telesrv/internal/domain"
	"telesrv/internal/store"
)

// The Layer 237 feed additions: the per-user feed settings projection
// (getSettings/setSelectedTab/setExpandedView/setForYouSettings), the
// hidden-from-feed channel set (getHiddenChannels/setChannelHidden) and
// feed.translatePosts. They extend the Layer 235 feed subsystem in feed.go and
// allocate no PTS, matching readFeed.
func (r *Router) registerFeedSettings(d *tlprofile.Dispatcher) {
	gateFeedHandler(r, d, tlprofile.SemanticMethodFeedGetSettings, func(ctx context.Context, req *tg.FeedGetSettingsRequest) (any, error) {
		return r.onFeedGetSettings(ctx, req)
	})
	gateFeedHandler(r, d, tlprofile.SemanticMethodFeedSetSelectedTab, func(ctx context.Context, req *tg.FeedSetSelectedTabRequest) (any, error) {
		return r.onFeedSetSelectedTab(ctx, req)
	})
	gateFeedHandler(r, d, tlprofile.SemanticMethodFeedSetExpandedView, func(ctx context.Context, req *tg.FeedSetExpandedViewRequest) (any, error) {
		return r.onFeedSetExpandedView(ctx, req)
	})
	gateFeedHandler(r, d, tlprofile.SemanticMethodFeedSetForYouSettings, func(ctx context.Context, req *tg.FeedSetForYouSettingsRequest) (any, error) {
		return r.onFeedSetForYouSettings(ctx, req)
	})
	gateFeedHandler(r, d, tlprofile.SemanticMethodFeedGetHiddenChannels, func(ctx context.Context, req *tg.FeedGetHiddenChannelsRequest) (any, error) {
		return r.onFeedGetHiddenChannels(ctx, req)
	})
	gateFeedHandler(r, d, tlprofile.SemanticMethodFeedSetChannelHidden, func(ctx context.Context, req *tg.FeedSetChannelHiddenRequest) (any, error) {
		return r.onFeedSetChannelHidden(ctx, req)
	})
	gateFeedHandler(r, d, tlprofile.SemanticMethodFeedTranslatePosts, func(ctx context.Context, req *tg.FeedTranslatePostsRequest) (any, error) {
		return r.onFeedTranslatePosts(ctx, req)
	})
}

// feedSettings fetches the viewer's settings, substituting the defaults when the
// store is absent or the viewer never changed anything. The returned FilterIDs
// slice is always non-nil so the required wire field encodes as an empty vector.
func (r *Router) feedSettings(ctx context.Context, userID int64) (store.FeedSettings, error) {
	defaults := store.FeedSettings{UserID: userID, FilterIDs: []int{}}
	if r.deps.Feed == nil {
		return defaults, nil
	}
	settings, found, err := r.deps.Feed.GetFeedSettings(ctx, userID)
	if err != nil {
		r.log.Warn("load feed settings failed", zap.Int64("user_id", userID), zap.Error(err))
		return store.FeedSettings{}, internalErr()
	}
	if !found {
		return defaults, nil
	}
	// Serve the same canonical, bounded shape getFeed accepts, so a row written by
	// an older/other writer (unsorted, containing negatives, or beyond
	// MaxFeedSourceFolders) cannot make feed.getSettings/getForYou return a vector
	// the viewer's own feed.getFeed refuses when sent back.
	if len(settings.FilterIDs) > 0 {
		canonical := canonicalSourceFilterIDs(settings.FilterIDs)
		// Drop ids that cannot round-trip through the store/wire, so getSettings
		// never serves a vector the viewer's own getFeed rejects (> MaxInt32).
		filtered := canonical[:0]
		for _, id := range canonical {
			if id <= math.MaxInt32 {
				filtered = append(filtered, id)
			}
		}
		canonical = filtered
		if len(canonical) > domain.MaxFeedSourceFolders {
			canonical = canonical[:domain.MaxFeedSourceFolders]
		}
		settings.FilterIDs = canonical
	}
	if settings.FilterIDs == nil {
		settings.FilterIDs = []int{}
	}
	return settings, nil
}

func tgFeedSettingsFromStore(settings store.FeedSettings) *tg.FeedSettings {
	out := &tg.FeedSettings{FilterIDs: append([]int(nil), settings.FilterIDs...)}
	if out.FilterIDs == nil {
		out.FilterIDs = []int{}
	}
	out.SetExcludeArchive(settings.ExcludeArchive)
	out.SetOpenAdded(settings.OpenAdded)
	out.SetExpandedView(settings.ExpandedView)
	if settings.ForYouTranslateToLang != "" {
		out.SetForYouTranslateToLang(settings.ForYouTranslateToLang)
	}
	if len(settings.ForYouDoNotTranslateLangs) > 0 {
		out.SetForYouDoNotTranslateLangs(append([]string(nil), settings.ForYouDoNotTranslateLangs...))
	}
	return out
}

func (r *Router) onFeedGetSettings(ctx context.Context, req *tg.FeedGetSettingsRequest) (*tg.FeedSettings, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	settings, err := r.feedSettings(ctx, userID)
	if err != nil {
		return nil, err
	}
	return tgFeedSettingsFromStore(settings), nil
}

func (r *Router) onFeedSetSelectedTab(ctx context.Context, req *tg.FeedSetSelectedTabRequest) (*tg.FeedSettings, error) {
	if req == nil {
		return nil, inputRequestInvalidErr()
	}
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	if r.deps.Feed == nil {
		return nil, internalErr()
	}
	// Capture the current settings first, so a post-write read failure can report
	// the committed change instead of a failed mutation.
	prev, err := r.feedSettings(ctx, userID)
	if err != nil {
		return nil, err
	}
	// Targeted update: only open_added changes, so a concurrent settings update is
	// not overwritten by a stale full-row write.
	if err := r.deps.Feed.SetFeedOpenAdded(ctx, userID, req.OpenAdded); err != nil {
		return nil, internalErr()
	}
	settings, err := r.feedSettings(ctx, userID)
	if err != nil {
		prev.OpenAdded = req.OpenAdded
		return tgFeedSettingsFromStore(prev), nil
	}
	return tgFeedSettingsFromStore(settings), nil
}

func (r *Router) onFeedSetExpandedView(ctx context.Context, req *tg.FeedSetExpandedViewRequest) (*tg.FeedSettings, error) {
	if req == nil {
		return nil, inputRequestInvalidErr()
	}
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	if r.deps.Feed == nil {
		return nil, internalErr()
	}
	prev, err := r.feedSettings(ctx, userID)
	if err != nil {
		return nil, err
	}
	if err := r.deps.Feed.SetFeedExpandedView(ctx, userID, req.ExpandedView); err != nil {
		return nil, internalErr()
	}
	settings, err := r.feedSettings(ctx, userID)
	if err != nil {
		prev.ExpandedView = req.ExpandedView
		return tgFeedSettingsFromStore(prev), nil
	}
	return tgFeedSettingsFromStore(settings), nil
}

func (r *Router) onFeedSetForYouSettings(ctx context.Context, req *tg.FeedSetForYouSettingsRequest) (*tg.FeedSettings, error) {
	if req == nil {
		return nil, inputRequestInvalidErr()
	}
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	// Only the fields whose flag is set are modified; an omitted field keeps its
	// stored value (matching the TL "only set fields change" contract). The update
	// touches only the For-You columns, so it cannot clobber a concurrent update.
	var translateToLang *string
	if value, ok := req.GetTranslateToLang(); ok {
		if !utf8.ValidString(value) || len(value) > domain.MaxTranslationLanguageBytes {
			return nil, limitInvalidErr()
		}
		translateToLang = &value
	}
	var langs []string
	langsSet := false
	if values, ok := req.GetDoNotTranslateLangs(); ok {
		if len(values) > domain.MaxFeedInterestCategories {
			return nil, limitInvalidErr()
		}
		for _, lang := range values {
			if !utf8.ValidString(lang) || len(lang) > domain.MaxTranslationLanguageBytes {
				return nil, limitInvalidErr()
			}
		}
		langs = append(make([]string, 0, len(values)), values...)
		langsSet = true
	}
	if translateToLang == nil && !langsSet {
		settings, err := r.feedSettings(ctx, userID)
		if err != nil {
			return nil, err
		}
		return tgFeedSettingsFromStore(settings), nil
	}
	if r.deps.Feed == nil {
		return nil, internalErr()
	}
	// Capture the current settings first, so a post-write read failure still reports
	// the committed change and notifies the other sessions.
	prev, err := r.feedSettings(ctx, userID)
	if err != nil {
		return nil, err
	}
	if err := r.deps.Feed.SetFeedForYouSettings(ctx, userID, translateToLang, langs); err != nil {
		return nil, internalErr()
	}
	settings, err := r.feedSettings(ctx, userID)
	if err != nil {
		settings = prev
		if translateToLang != nil {
			settings.ForYouTranslateToLang = *translateToLang
		}
		if langsSet {
			settings.ForYouDoNotTranslateLangs = append([]string(nil), langs...)
		}
	}
	// updateForYouSettings notifies the account's other sessions that the For-You
	// translation preferences changed; the caller already gets the new settings.
	r.pushUserMessage(ctx, userID, "push for-you settings", &tg.Updates{
		Updates: []tg.UpdateClass{&tg.UpdateForYouSettings{Settings: *tgFeedSettingsFromStore(settings)}},
		Date:    int(r.clock.Now().Unix()),
	})
	return tgFeedSettingsFromStore(settings), nil
}

func (r *Router) onFeedGetHiddenChannels(ctx context.Context, req *tg.FeedGetHiddenChannelsRequest) (*tg.FeedHiddenChannels, error) {
	if req == nil {
		return nil, inputRequestInvalidErr()
	}
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	limit := req.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > domain.MaxFeedChannels {
		limit = domain.MaxFeedChannels
	}
	// The offset is an opaque cursor over the stored rows (not an index into the
	// readability-filtered set), so a channel that becomes unreadable between page
	// requests cannot shift the position and skip an entry.
	var cursor *feedHiddenCursor
	if req.Offset != "" {
		parsed, ok := parseFeedHiddenCursor(req.Offset)
		if !ok {
			return nil, inputRequestInvalidErr()
		}
		cursor = &parsed
	}

	entries := []store.FeedHiddenChannel{}
	if r.deps.Feed != nil {
		stored, err := r.deps.Feed.ListFeedHiddenChannels(ctx, userID, domain.MaxFeedChannels)
		if err != nil {
			return nil, internalErr()
		}
		entries = stored
	}

	query := ""
	if value, ok := req.GetQuery(); ok {
		query = strings.ToLower(strings.TrimSpace(value))
		if utf8.RuneCountInString(query) > domain.MaxFeedEventStringLength {
			return nil, limitInvalidErr()
		}
	}

	// Resolve the whole set (one batched GetChannels call) so the readable set
	// drives Count; the full projection is needed even without a query, since stale
	// rows (a channel that became unreadable without cleanup) must not inflate the
	// count.
	allByID, err := r.resolveFeedHiddenChannels(ctx, userID, entries)
	if err != nil {
		return nil, internalErr()
	}
	visible := func(entry store.FeedHiddenChannel) (domain.Channel, bool) {
		// The resolution map is keyed by channel id and filled only from channel
		// rows, so a non-channel stored peer must not match a same-id channel.
		if entry.Peer.Type != domain.PeerTypeChannel {
			return domain.Channel{}, false
		}
		channel, ok := allByID[entry.Peer.ID]
		if !ok {
			return domain.Channel{}, false
		}
		if query != "" && !strings.Contains(strings.ToLower(channel.Title), query) {
			return domain.Channel{}, false
		}
		return channel, true
	}
	total := 0
	for _, entry := range entries {
		if _, ok := visible(entry); ok {
			total++
		}
	}

	// Walk the stored rows from after the cursor, collecting up to limit visible
	// items; the cursor advances past every raw row scanned, so an unreadable row
	// is skipped once and never re-scanned.
	start := 0
	if cursor != nil {
		for start < len(entries) && feedHiddenOrderedAtOrBefore(entries[start], *cursor) {
			start++
		}
	}
	items := make([]tg.FeedHiddenChannel, 0, limit)
	pageChannels := make([]domain.Channel, 0, limit)
	seen := make(map[int64]struct{}, limit)
	next := start
	for next < len(entries) && len(items) < limit {
		entry := entries[next]
		next++
		channel, ok := visible(entry)
		if !ok {
			continue
		}
		items = append(items, tg.FeedHiddenChannel{Peer: tgPeer(entry.Peer), HiddenAt: entry.HiddenAt})
		if _, dup := seen[entry.Peer.ID]; !dup {
			seen[entry.Peer.ID] = struct{}{}
			pageChannels = append(pageChannels, channel)
		}
	}
	out := &tg.FeedHiddenChannels{
		Count: total,
		Items: items,
		Chats: tgChannels(userID, pageChannels),
		Users: []tg.UserClass{},
	}
	if next < len(entries) {
		out.NextOffset = encodeFeedHiddenCursor(entries[next-1])
	}
	return out, nil
}

// feedHiddenCursor identifies a hidden-channel row in the store's
// (hidden_at desc, peer type asc, peer id asc) order.
type feedHiddenCursor struct {
	hiddenAt int
	peerType domain.PeerType
	peerID   int64
}

func encodeFeedHiddenCursor(entry store.FeedHiddenChannel) string {
	return strconv.Itoa(entry.HiddenAt) + ":" + string(entry.Peer.Type) + ":" + strconv.FormatInt(entry.Peer.ID, 10)
}

func parseFeedHiddenCursor(value string) (feedHiddenCursor, bool) {
	parts := strings.SplitN(value, ":", 3)
	if len(parts) != 3 {
		return feedHiddenCursor{}, false
	}
	hiddenAt, err := strconv.Atoi(parts[0])
	if err != nil {
		return feedHiddenCursor{}, false
	}
	peerID, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil {
		return feedHiddenCursor{}, false
	}
	return feedHiddenCursor{hiddenAt: hiddenAt, peerType: domain.PeerType(parts[1]), peerID: peerID}, true
}

// feedHiddenOrderedAtOrBefore reports whether entry sorts at or before cursor in
// the store order, i.e. has already been served.
func feedHiddenOrderedAtOrBefore(entry store.FeedHiddenChannel, cursor feedHiddenCursor) bool {
	if entry.HiddenAt != cursor.hiddenAt {
		return entry.HiddenAt > cursor.hiddenAt
	}
	if entry.Peer.Type != cursor.peerType {
		return entry.Peer.Type < cursor.peerType
	}
	return entry.Peer.ID <= cursor.peerID
}

// resolveFeedHiddenChannels resolves the readable channel projections for the
// given hidden entries, skipping deleted/forbidden views (so a guessed or stale
// id cannot surface channel metadata).
func (r *Router) resolveFeedHiddenChannels(ctx context.Context, userID int64, entries []store.FeedHiddenChannel) (map[int64]domain.Channel, error) {
	channelIDs := make([]int64, 0, len(entries))
	seen := make(map[int64]struct{}, len(entries))
	for _, entry := range entries {
		if entry.Peer.Type != domain.PeerTypeChannel || entry.Peer.ID == 0 {
			continue
		}
		if _, dup := seen[entry.Peer.ID]; dup {
			continue
		}
		seen[entry.Peer.ID] = struct{}{}
		channelIDs = append(channelIDs, entry.Peer.ID)
	}
	channelByID := map[int64]domain.Channel{}
	if len(channelIDs) == 0 || r.deps.Channels == nil {
		return channelByID, nil
	}
	views, err := r.deps.Channels.GetChannels(ctx, userID, channelIDs)
	if err != nil {
		// A channel-store failure must not look like "no hidden channels".
		return nil, err
	}
	for _, view := range views {
		if view.Channel.ID == 0 || view.Channel.Deleted || view.Forbidden {
			continue
		}
		channelByID[view.Channel.ID] = view.Channel
	}
	return channelByID, nil
}

func (r *Router) onFeedSetChannelHidden(ctx context.Context, req *tg.FeedSetChannelHiddenRequest) (bool, error) {
	if req == nil {
		return false, inputRequestInvalidErr()
	}
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return false, internalErr()
	}
	if r.deps.Feed == nil {
		return false, internalErr()
	}
	if req.Hidden {
		// Validate the channel with the caller's access before storing the hidden
		// entry: channelIDFromInput alone returns an id without an authorization
		// check for an InputChannelFromMessage or an access-hash-less InputChannel,
		// which would let a caller hide an arbitrary/nonexistent id.
		_, view, err := r.channelView(ctx, req.Channel)
		if err != nil {
			return false, err
		}
		if view.Channel.ID == 0 || view.Channel.Deleted || view.Forbidden {
			return false, channelInvalidErr(domain.ErrChannelPrivate)
		}
		channelID := view.Channel.ID
		peer := domain.Peer{Type: domain.PeerTypeChannel, ID: channelID}
		// Bound the hidden set so getFeed/getHiddenChannels stay bounded; a
		// re-hide of an already-hidden channel is still allowed. The cap counts the
		// channels the viewer can still read: a stale row (kept across a leave/ban so
		// the preference survives a rejoin) can neither be listed nor removed by the
		// client, so it must not consume the cap forever. When the raw store is full
		// of stale rows, prune them to make room.
		existing, err := r.deps.Feed.ListFeedHiddenChannels(ctx, userID, domain.MaxFeedChannels+1)
		if err != nil {
			return false, internalErr()
		}
		already := false
		for _, entry := range existing {
			if entry.Peer.Type == domain.PeerTypeChannel && entry.Peer.ID == channelID {
				already = true
				break
			}
		}
		if !already && len(existing) >= domain.MaxFeedChannels {
			// The raw set is at the cap, so it must be resolved to decide whether any
			// of it is stale. Below the cap the readable count is necessarily below it
			// and no pruning is needed, so neither the resolution nor the extra
			// channel-store read happens.
			allByID, err := r.resolveFeedHiddenChannels(ctx, userID, existing)
			if err != nil {
				return false, internalErr()
			}
			readable := 0
			stale := make([]store.FeedHiddenChannel, 0)
			for _, entry := range existing {
				if entry.Peer.Type != domain.PeerTypeChannel {
					// A non-channel row is never served by getHiddenChannels and never
					// counted, so it is prunable rather than a readable entry.
					stale = append(stale, entry)
					continue
				}
				if _, ok := allByID[entry.Peer.ID]; ok {
					readable++
					continue
				}
				stale = append(stale, entry)
			}
			if readable >= domain.MaxFeedChannels {
				return false, limitInvalidErr()
			}
			for _, entry := range stale {
				if err := r.deps.Feed.DeleteFeedHiddenChannel(ctx, userID, entry.Peer); err != nil {
					r.log.Warn("prune unreadable hidden channel failed",
						zap.Int64("user_id", userID), zap.Int64("channel_id", entry.Peer.ID), zap.Error(err))
				}
			}
		}
		if err := r.deps.Feed.SetFeedHiddenChannel(ctx, userID, peer, int(r.clock.Now().Unix())); err != nil {
			if errors.Is(err, store.ErrFeedCapExceeded) {
				return false, limitInvalidErr()
			}
			return false, internalErr()
		}
		return true, nil
	}
	channelID, err := r.channelIDFromInput(ctx, userID, req.Channel)
	if err != nil {
		return false, err
	}
	peer := domain.Peer{Type: domain.PeerTypeChannel, ID: channelID}
	if err := r.deps.Feed.DeleteFeedHiddenChannel(ctx, userID, peer); err != nil {
		return false, internalErr()
	}
	return true, nil
}

func (r *Router) onFeedTranslatePosts(ctx context.Context, req *tg.FeedTranslatePostsRequest) (*tg.MessagesTranslateResult, error) {
	if req == nil || len(req.Posts) == 0 {
		return nil, inputTextEmptyErr()
	}
	if len(req.Posts) > domain.MaxTranslationTexts {
		return nil, limitInvalidErr()
	}
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	if r.deps.Translation == nil {
		return nil, translationsDisabledErr()
	}
	if err := r.requireTranslationUser(ctx, userID); err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.ToLang) == "" || len(req.ToLang) > domain.MaxTranslationLanguageBytes || !utf8.ValidString(req.ToLang) {
		return nil, toLangInvalidErr()
	}

	// Validate the input and bucket it so the translation provider is called at
	// most once for all caller text and once per distinct peer for message refs
	// (TranslationRequest is either Texts or Peer+IDs, not both).
	out := make([]tg.TextWithEntities, len(req.Posts))
	var texts []domain.TranslationText
	var textIndexes []int
	type peerGroup struct {
		peer domain.Peer
		ids  []int
		idxs []int
	}
	groupOrder := make([]domain.Peer, 0)
	groups := make(map[domain.Peer]*peerGroup)
	for i, post := range req.Posts {
		switch value := post.(type) {
		case *tg.InputFeedPostText:
			// Bound each text independently of the count (the service also bounds
			// the total input bytes).
			if !utf8.ValidString(value.Text.Text) || len(value.Text.Text) > domain.MaxTranslationInputBytes {
				return nil, limitInvalidErr()
			}
			texts = append(texts, domain.TranslationText{
				Text:     value.Text.Text,
				Entities: domainMessageEntitiesForViewer(userID, value.Text.Entities),
			})
			textIndexes = append(textIndexes, i)
		case *tg.InputFeedPost:
			if value.MsgID <= 0 || value.MsgID > domain.MaxMessageBoxID {
				return nil, msgIDInvalidErr()
			}
			peer, err := r.checkedTranslationPeer(ctx, userID, value.Peer)
			if err != nil {
				return nil, r.translationPeerRPCError(ctx, userID, err)
			}
			group := groups[peer]
			if group == nil {
				group = &peerGroup{peer: peer}
				groups[peer] = group
				groupOrder = append(groupOrder, peer)
			}
			group.ids = append(group.ids, value.MsgID)
			group.idxs = append(group.idxs, i)
		default:
			return nil, inputRequestInvalidErr()
		}
	}

	if len(texts) > 0 {
		result, err := r.deps.Translation.Translate(ctx, domain.TranslationRequest{
			UserID: userID,
			ToLang: req.ToLang,
			Texts:  texts,
		})
		if err != nil {
			return nil, translationRPCErr(err)
		}
		translated := translationTextsToTL(result.Texts)
		if len(translated) != len(textIndexes) {
			return nil, internalErr()
		}
		for k, index := range textIndexes {
			out[index] = translated[k]
		}
	}
	for _, peer := range groupOrder {
		group := groups[peer]
		result, err := r.deps.Translation.Translate(ctx, domain.TranslationRequest{
			UserID: userID,
			Peer:   group.peer,
			IDs:    group.ids,
			ToLang: req.ToLang,
		})
		if err != nil {
			return nil, translationRPCErr(err)
		}
		translated := translationTextsToTL(result.Texts)
		if len(translated) != len(group.idxs) {
			return nil, internalErr()
		}
		for k, index := range group.idxs {
			out[index] = translated[k]
		}
	}
	return &tg.MessagesTranslateResult{Result: out}, nil
}

func translationTextsToTL(texts []domain.TranslationText) []tg.TextWithEntities {
	out := make([]tg.TextWithEntities, 0, len(texts))
	for _, text := range texts {
		out = append(out, tg.TextWithEntities{
			Text:     text.Text,
			Entities: tgMessageEntities(text.Entities),
		})
	}
	return out
}
