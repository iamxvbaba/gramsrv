package rpc

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"

	"github.com/iamxvbaba/td/tg"

	"github.com/iamxvbaba/td/tlprofile"
	"telesrv/internal/domain"
)

const (
	maxStatsPublicForwardsLimit = 100
	maxStatsOffsetLength        = 128
	maxStatsGraphTokenLength    = 1024
	statsGraphTokenVersion      = 1
	statsGraphTokenTTLSeconds   = 3600
	statsGraphCacheTTLSeconds   = 300
)

func (r *Router) registerStats(d *tlprofile.Dispatcher) {
	registerRPC[*tg.StatsGetBroadcastStatsRequest](d, tlprofile.SemanticMethodStatsGetBroadcastStats, func(ctx context.Context, layerRequest *tg.StatsGetBroadcastStatsRequest) (any, error) {
		return r.onStatsGetBroadcastStats(ctx, layerRequest)
	})
	registerRPC[*tg.StatsGetMegagroupStatsRequest](d, tlprofile.SemanticMethodStatsGetMegagroupStats, func(ctx context.Context, layerRequest *tg.StatsGetMegagroupStatsRequest) (any, error) {
		return r.onStatsGetMegagroupStats(ctx, layerRequest)
	})
	registerRPC[*tg.StatsGetMessageStatsRequest](d, tlprofile.SemanticMethodStatsGetMessageStats, func(ctx context.Context, layerRequest *tg.StatsGetMessageStatsRequest) (any, error) {
		return r.onStatsGetMessageStats(ctx, layerRequest)
	})
	registerRPC[*tg.StatsGetMessagePublicForwardsRequest](d, tlprofile.SemanticMethodStatsGetMessagePublicForwards, func(ctx context.Context, layerRequest *tg.StatsGetMessagePublicForwardsRequest) (any, error) {
		return r.onStatsGetMessagePublicForwards(ctx, layerRequest)
	})
	registerRPC[*tg.StatsLoadAsyncGraphRequest](d, tlprofile.SemanticMethodStatsLoadAsyncGraph, func(ctx context.Context, layerRequest *tg.StatsLoadAsyncGraphRequest) (any, error) {
		return r.onStatsLoadAsyncGraph(ctx, layerRequest)
	})
	registerRPC[*tg.StatsGetStoryStatsRequest](d, tlprofile.SemanticMethodStatsGetStoryStats, func(ctx context.Context, layerRequest *tg.StatsGetStoryStatsRequest) (any, error) {
		return r.onStatsGetStoryStats(ctx, layerRequest)
	})
	registerRPC[*tg.StatsGetStoryPublicForwardsRequest](d, tlprofile.SemanticMethodStatsGetStoryPublicForwards, func(ctx context.Context, layerRequest *tg.StatsGetStoryPublicForwardsRequest) (any, error) {
		return r.onStatsGetStoryPublicForwards(ctx, layerRequest)
	})
	registerRPC[*tg.StatsGetPollStatsRequest](d, tlprofile.SemanticMethodStatsGetPollStats, func(ctx context.Context, layerRequest *tg.StatsGetPollStatsRequest) (any, error) {
		return r.onStatsGetPollStats(ctx, layerRequest)
	})
}

type storyStatsService interface {
	GetStats(ctx context.Context, viewerUserID int64, req domain.StoryStatsRequest) (domain.StoryStats, error)
}

type storyLookupService interface {
	StoryExists(ctx context.Context, viewerUserID int64, peer domain.Peer, storyID int) (bool, error)
}

type pollStatsService interface {
	GetStats(ctx context.Context, req domain.PollStatsRequest) (domain.PollStats, error)
}

type channelStoryStatsService interface {
	GetChannelStoryStats(ctx context.Context, viewerUserID int64, req domain.ChannelStoryStatsRequest) (domain.ChannelStoryStats, error)
}

func (r *Router) enrichBroadcastStoryStats(ctx context.Context, viewerUserID int64, stats domain.ChannelStats) domain.ChannelStats {
	if stats.StoryStatsResolved || r.deps.Stories == nil {
		return stats
	}
	service, ok := r.deps.Stories.(channelStoryStatsService)
	if !ok {
		return stats
	}
	storyStats, err := service.GetChannelStoryStats(ctx, viewerUserID, domain.ChannelStoryStatsRequest{
		Owner: domain.Peer{Type: domain.PeerTypeChannel, ID: stats.Channel.ID}, Period: stats.Period,
	})
	if err != nil {
		return stats
	}
	stats.ViewsPerStory = storyStats.ViewsPerStory
	stats.SharesPerStory = storyStats.SharesPerStory
	stats.ReactionsPerStory = storyStats.ReactionsPerStory
	stats.RecentStories = storyStats.RecentStories
	dayIndex := make(map[int]int, len(stats.Days))
	for i, day := range stats.Days {
		dayIndex[day.Date] = i
	}
	for _, storyDay := range storyStats.Days {
		if i, ok := dayIndex[storyDay.Date]; ok {
			stats.Days[i].StoryViews = storyDay.StoryViews
			stats.Days[i].StoryShares = storyDay.StoryShares
			stats.Days[i].StoryReactions = storyDay.StoryReactions
			stats.Days[i].StoryByReaction = storyDay.StoryByReaction
		}
	}
	stats.StoryStatsResolved = true
	return stats
}

func (r *Router) onStatsGetBroadcastStats(ctx context.Context, req *tg.StatsGetBroadcastStatsRequest) (*tg.StatsBroadcastStats, error) {
	view, err := r.statsChannelView(ctx, req.Channel)
	if err != nil {
		return nil, err
	}
	if !view.Channel.Broadcast {
		return nil, tgerr400("BROADCAST_REQUIRED")
	}
	period := r.statsPeriod()
	stats, err := r.deps.Channels.GetStats(ctx, view.Self.UserID, domain.ChannelStatsRequest{
		ChannelID: view.Channel.ID,
		Period:    period,
	})
	if err != nil {
		return nil, statsServiceErr(err)
	}
	stats = r.enrichBroadcastStoryStats(ctx, view.Self.UserID, stats)
	return r.tgBroadcastStats(view.Self.UserID, req.Dark, stats), nil
}

func (r *Router) onStatsGetMegagroupStats(ctx context.Context, req *tg.StatsGetMegagroupStatsRequest) (*tg.StatsMegagroupStats, error) {
	view, err := r.statsChannelView(ctx, req.Channel)
	if err != nil {
		return nil, err
	}
	if !view.Channel.Megagroup {
		return nil, tgerr400("MEGAGROUP_REQUIRED")
	}
	period := r.statsPeriod()
	stats, err := r.deps.Channels.GetStats(ctx, view.Self.UserID, domain.ChannelStatsRequest{
		ChannelID: view.Channel.ID,
		Period:    period,
	})
	if err != nil {
		return nil, statsServiceErr(err)
	}
	return r.tgMegagroupStats(ctx, view.Self.UserID, req.Dark, stats), nil
}

func (r *Router) onStatsGetMessageStats(ctx context.Context, req *tg.StatsGetMessageStatsRequest) (*tg.StatsMessageStats, error) {
	if req.MsgID <= 0 || req.MsgID > domain.MaxMessageBoxID {
		return nil, messageIDInvalidErr()
	}
	view, err := r.statsChannelView(ctx, req.Channel)
	if err != nil {
		return nil, err
	}
	period := r.statsPeriod()
	stats, err := r.deps.Channels.GetMessageStats(ctx, view.Self.UserID, domain.ChannelMessageStatsRequest{
		ChannelID: view.Channel.ID,
		MessageID: req.MsgID,
		Period:    period,
	})
	if err != nil {
		return nil, statsServiceErr(err)
	}
	claim := statsGraphTokenClaim{
		Kind: statsTokenKindMessage, ViewerUserID: view.Self.UserID, ChannelID: view.Channel.ID,
		MessageID: req.MsgID, Dark: req.Dark, MinDate: period.MinDate, MaxDate: period.MaxDate,
	}
	return &tg.StatsMessageStats{
		ViewsGraph:              r.messageGraph(claim.withGraph("message_views"), stats),
		ReactionsByEmotionGraph: r.messageGraph(claim.withGraph("message_reactions"), stats),
	}, nil
}

func (r *Router) onStatsGetMessagePublicForwards(ctx context.Context, req *tg.StatsGetMessagePublicForwardsRequest) (*tg.StatsPublicForwards, error) {
	if req.MsgID <= 0 || req.MsgID > domain.MaxMessageBoxID {
		return nil, messageIDInvalidErr()
	}
	if req.Limit < 0 || req.Limit > maxStatsPublicForwardsLimit {
		return nil, limitInvalidErr()
	}
	if len(req.Offset) > maxStatsOffsetLength {
		return nil, tgerr400("OFFSET_INVALID")
	}
	view, err := r.statsChannelView(ctx, req.Channel)
	if err != nil {
		return nil, err
	}
	limit := req.Limit
	if limit <= 0 {
		limit = maxStatsPublicForwardsLimit
	}
	list, err := r.deps.Channels.ListMessagePublicForwards(ctx, view.Self.UserID, domain.ChannelMessagePublicForwardListRequest{
		ChannelID: view.Channel.ID,
		MessageID: req.MsgID,
		Offset:    req.Offset,
		Limit:     limit,
	})
	if err != nil {
		return nil, statsServiceErr(err)
	}
	views := make([]domain.StoryView, 0, len(list.Messages))
	for _, message := range list.Messages {
		views = append(views, domain.StoryView{Date: message.Date, PublicForward: &domain.StoryPublicForward{Message: message}})
	}
	return r.tgStatsPublicForwards(ctx, view.Self.UserID, domain.StoryPublicForwardList{
		Count: list.Count, Forwards: views, NextOffset: list.NextOffset,
	}), nil
}

func statsGraphError(message string) tg.StatsGraphClass {
	return &tg.StatsGraphError{Error: message}
}

func (r *Router) onStatsLoadAsyncGraph(ctx context.Context, req *tg.StatsLoadAsyncGraphRequest) (tg.StatsGraphClass, error) {
	if req == nil || len(req.Token) == 0 || len(req.Token) > maxStatsGraphTokenLength {
		return statsGraphError("GRAPH_INVALID_RELOAD"), nil
	}
	now := int(r.clock.Now().Unix())
	claim, ok := r.parseStatsGraphToken(req.Token, now)
	if !ok {
		return statsGraphError("GRAPH_INVALID_RELOAD"), nil
	}
	userID, _, err := r.currentUserID(ctx)
	if err != nil || userID == 0 || userID != claim.ViewerUserID {
		return statsGraphError("GRAPH_INVALID_RELOAD"), nil
	}
	period := domain.StatsPeriod{MinDate: claim.MinDate, MaxDate: claim.MaxDate}
	if !period.Valid() {
		return statsGraphError("GRAPH_INVALID_RELOAD"), nil
	}
	if x, hasX := req.GetX(); hasX {
		zoomed, ok := zoomStatsGraphPeriod(period, x, claim.Graph == "weekdays")
		if !ok {
			return statsGraphError("GRAPH_INVALID_RELOAD"), nil
		}
		period = zoomed
	}
	claim.MinDate, claim.MaxDate = period.MinDate, period.MaxDate
	var graph tg.StatsGraphClass
	switch claim.Kind {
	case statsTokenKindBroadcast, statsTokenKindMegagroup:
		if r.deps.Channels == nil || claim.ChannelID == 0 {
			return statsGraphError("GRAPH_INVALID_RELOAD"), nil
		}
		view, err := r.deps.Channels.GetChannel(ctx, userID, claim.ChannelID)
		if err != nil || userID == 0 ||
			(view.Self.Role != domain.ChannelRoleCreator && view.Self.Role != domain.ChannelRoleAdmin) {
			return statsGraphError("GRAPH_INVALID_RELOAD"), nil
		}
		if claim.Kind == statsTokenKindBroadcast && !view.Channel.Broadcast {
			return statsGraphError("GRAPH_INVALID_RELOAD"), nil
		}
		if claim.Kind == statsTokenKindMegagroup && !view.Channel.Megagroup {
			return statsGraphError("GRAPH_INVALID_RELOAD"), nil
		}
		if cached, ok := r.cachedStatsGraph(ctx, claim, now); ok {
			return cached, nil
		}
		stats, err := r.deps.Channels.GetStats(ctx, userID, domain.ChannelStatsRequest{
			ChannelID: claim.ChannelID, Period: period,
		})
		if err != nil {
			return statsGraphError("GRAPH_INVALID_RELOAD"), nil
		}
		if claim.Kind == statsTokenKindBroadcast {
			stats = r.enrichBroadcastStoryStats(ctx, userID, stats)
			graph = r.broadcastGraph(claim, stats)
		} else {
			graph = r.megagroupGraph(claim, stats)
		}
	case statsTokenKindMessage:
		if r.deps.Channels == nil || claim.ChannelID == 0 || claim.MessageID <= 0 {
			return statsGraphError("GRAPH_INVALID_RELOAD"), nil
		}
		view, err := r.deps.Channels.GetChannel(ctx, userID, claim.ChannelID)
		if err != nil || (view.Self.Role != domain.ChannelRoleCreator && view.Self.Role != domain.ChannelRoleAdmin) {
			return statsGraphError("GRAPH_INVALID_RELOAD"), nil
		}
		history, err := r.deps.Channels.GetMessages(ctx, userID, claim.ChannelID, []int{claim.MessageID})
		if err != nil || !channelHistoryHasMessage(history, claim.MessageID) {
			return statsGraphError("GRAPH_INVALID_RELOAD"), nil
		}
		if cached, ok := r.cachedStatsGraph(ctx, claim, now); ok {
			return cached, nil
		}
		stats, err := r.deps.Channels.GetMessageStats(ctx, userID, domain.ChannelMessageStatsRequest{
			ChannelID: claim.ChannelID, MessageID: claim.MessageID, Period: period,
		})
		if err != nil {
			return statsGraphError("GRAPH_INVALID_RELOAD"), nil
		}
		graph = r.messageGraph(claim, stats)
	case statsTokenKindStory:
		if r.deps.Stories == nil || claim.PeerID == 0 || claim.StoryID <= 0 {
			return statsGraphError("GRAPH_INVALID_RELOAD"), nil
		}
		peer := domain.Peer{Type: domain.PeerType(claim.PeerType), ID: claim.PeerID}
		if err := r.deps.Stories.CanViewStoryStats(ctx, userID, peer); err != nil {
			return statsGraphError("GRAPH_INVALID_RELOAD"), nil
		}
		service, ok := r.deps.Stories.(storyStatsService)
		if !ok {
			return statsGraphError("GRAPH_NOT_AVAILABLE"), nil
		}
		if lookup, ok := r.deps.Stories.(storyLookupService); ok {
			exists, err := lookup.StoryExists(ctx, userID, peer, claim.StoryID)
			if err != nil || !exists {
				return statsGraphError("GRAPH_INVALID_RELOAD"), nil
			}
		} else {
			storyList, err := r.deps.Stories.GetStoriesByID(ctx, userID, peer, []int{claim.StoryID}, now)
			if err != nil || !storyListHasLiveStory(storyList, claim.StoryID) {
				return statsGraphError("GRAPH_INVALID_RELOAD"), nil
			}
		}
		if cached, ok := r.cachedStatsGraph(ctx, claim, now); ok {
			return cached, nil
		}
		stats, err := service.GetStats(ctx, userID, domain.StoryStatsRequest{Owner: peer, StoryID: claim.StoryID, Period: period})
		if err != nil {
			return statsGraphError("GRAPH_INVALID_RELOAD"), nil
		}
		graph = r.storyGraph(claim, stats)
	case statsTokenKindPoll:
		if r.deps.Polls == nil || claim.PollID == 0 || claim.PeerID == 0 || claim.PeerType == "" || claim.MessageID <= 0 {
			return statsGraphError("GRAPH_INVALID_RELOAD"), nil
		}
		peer := domain.Peer{Type: domain.PeerType(claim.PeerType), ID: claim.PeerID}
		authorizedPollID, allowed, err := r.authorizePollStats(ctx, userID, peer, claim.MessageID)
		if err != nil || !allowed || authorizedPollID != claim.PollID {
			return statsGraphError("GRAPH_INVALID_RELOAD"), nil
		}
		service, ok := r.deps.Polls.(pollStatsService)
		if !ok {
			return statsGraphError("GRAPH_NOT_AVAILABLE"), nil
		}
		if cached, ok := r.cachedStatsGraph(ctx, claim, now); ok {
			return cached, nil
		}
		stats, err := service.GetStats(ctx, domain.PollStatsRequest{PollID: claim.PollID, Period: period})
		if err != nil {
			return statsGraphError("GRAPH_INVALID_RELOAD"), nil
		}
		graph = r.pollGraph(claim, stats)
	default:
		return statsGraphError("GRAPH_INVALID_RELOAD"), nil
	}
	if graph == nil {
		return statsGraphError("GRAPH_INVALID_RELOAD"), nil
	}
	r.storeStatsGraphCache(ctx, claim, graph, now)
	return graph, nil
}

func (r *Router) onStatsGetStoryStats(ctx context.Context, req *tg.StatsGetStoryStatsRequest) (*tg.StatsStoryStats, error) {
	if req.ID <= 0 || req.ID > domain.MaxStoryID {
		return nil, storyIDInvalidErr()
	}
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	peer, err := r.checkedDomainPeerFromInputPeer(ctx, userID, req.Peer)
	if err != nil {
		return nil, err
	}
	if r.deps.Stories != nil {
		if err := r.deps.Stories.CanViewStoryStats(ctx, userID, peer); err != nil {
			return nil, storyErr(err)
		}
	}
	period := r.statsPeriod()
	claim := statsGraphTokenClaim{
		Kind: statsTokenKindStory, ViewerUserID: userID,
		PeerType: string(peer.Type), PeerID: peer.ID, StoryID: req.ID,
		Dark: req.Dark, MinDate: period.MinDate, MaxDate: period.MaxDate,
	}
	if r.deps.Stories != nil {
		if service, ok := r.deps.Stories.(storyStatsService); ok {
			stats, loadErr := service.GetStats(ctx, userID, domain.StoryStatsRequest{
				Owner: peer, StoryID: req.ID, Period: period,
			})
			if loadErr == nil {
				return &tg.StatsStoryStats{
					ViewsGraph:              r.storyGraph(claim.withGraph("story_views"), stats),
					ReactionsByEmotionGraph: r.storyGraph(claim.withGraph("story_reactions"), stats),
				}, nil
			}
			if !errors.Is(loadErr, domain.ErrStoryNotFound) {
				return nil, storyErr(loadErr)
			}
		}
	}
	// Lenient fallback for lightweight StoryService test doubles or a missing
	// story: preserve the historical empty snapshot shape instead of failing.
	date := int(r.clock.Now().Unix()) - 1
	views := 0
	reactions := []domain.ChannelMessageReactionCount(nil)
	if r.deps.Stories != nil {
		list, loadErr := r.deps.Stories.GetStoriesByID(ctx, userID, peer, []int{req.ID}, int(r.clock.Now().Unix()))
		if loadErr != nil {
			return nil, storyErr(loadErr)
		}
		for _, story := range list.Stories {
			if story.ID != req.ID || story.Owner != peer || story.Deleted {
				continue
			}
			date = story.Date
			views = story.Views.ViewsCount
			reactions = story.Views.Reactions
			break
		}
	}
	now := int(r.clock.Now().Unix())
	if date <= 0 || date >= now {
		date = now - 1
	}
	days := []domain.ChannelStatsDay{{Date: statsDayStart(date)}, {Date: statsDayStart(now)}}
	days[len(days)-1].Views = views
	for _, item := range reactions {
		days[len(days)-1].Reactions += item.Count
		days[len(days)-1].ByReaction = append(days[len(days)-1].ByReaction, domain.StatsReactionCount{Reaction: item.Reaction, Count: item.Count})
	}
	emptyClaim := claim
	emptyClaim.MinDate, emptyClaim.MaxDate = 0, 0
	emptyClaim.Kind = ""
	viewsClaim := emptyClaim.withGraph("story_views")
	reactionsClaim := emptyClaim.withGraph("story_reactions")
	return &tg.StatsStoryStats{
		ViewsGraph:              r.storyGraph(viewsClaim, domain.StoryStats{Days: days}),
		ReactionsByEmotionGraph: r.storyGraph(reactionsClaim, domain.StoryStats{Days: days}),
	}, nil
}

func (r *Router) onStatsGetStoryPublicForwards(ctx context.Context, req *tg.StatsGetStoryPublicForwardsRequest) (*tg.StatsPublicForwards, error) {
	if req.ID <= 0 || req.ID > domain.MaxStoryID {
		return nil, storyIDInvalidErr()
	}
	if req.Limit < 0 || req.Limit > maxStatsPublicForwardsLimit {
		return nil, limitInvalidErr()
	}
	if len(req.Offset) > maxStatsOffsetLength {
		return nil, tgerr400("OFFSET_INVALID")
	}
	if err := domain.ValidateStoryInteractionOffset(req.Offset, false); err != nil {
		return nil, storyErr(err)
	}
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	peer, err := r.checkedDomainPeerFromInputPeer(ctx, userID, req.Peer)
	if err != nil {
		return nil, err
	}
	if r.deps.Stories == nil || userID == 0 {
		return emptyStatsPublicForwards(), nil
	}
	limit := req.Limit
	if limit <= 0 || limit > domain.MaxStoryInteractionListLimit {
		limit = domain.MaxStoryInteractionListLimit
	}
	storyForwards, err := r.deps.Stories.GetStoryPublicForwards(ctx, userID, domain.StoryPublicForwardListRequest{
		ViewerUserID: userID,
		Owner:        peer,
		StoryID:      req.ID,
		Offset:       req.Offset,
		Limit:        limit,
	})
	if err != nil {
		return nil, storyErr(err)
	}
	messageForwards := domain.StoryMessageForwardList{}
	if r.deps.Channels != nil {
		messageForwards, err = r.deps.Channels.ListStoryMessageForwards(ctx, userID, domain.StoryMessageForwardListRequest{
			ViewerUserID:  userID,
			Owner:         peer,
			StoryID:       req.ID,
			Offset:        req.Offset,
			Limit:         limit,
			ForwardsFirst: true,
		})
		if err != nil {
			return nil, storyErr(err)
		}
	}
	hasMore := storyInteractionSourcesHaveMore(len(storyForwards.Forwards), len(messageForwards.Forwards), limit, storyForwards.NextOffset != "" || messageForwards.NextOffset != "")
	forwards := mergeStoryInteractionViews(storyForwards.Forwards, messageForwards.Forwards, limit, false, true)
	return r.tgStatsPublicForwards(ctx, userID, domain.StoryPublicForwardList{
		Count:      storyForwards.Count + messageForwards.Count,
		Forwards:   forwards,
		NextOffset: nextStoryInteractionOffset(forwards, limit, false, true, hasMore),
	}), nil
}

// authorizePollStats resolves a poll message and enforces poll-stats access:
// channel polls require the channel creator/admin role, while private polls
// require the poll creator or the message sender. The returned poll ID is used
// both for the stats query and for async token ownership revalidation.
func (r *Router) authorizePollStats(ctx context.Context, userID int64, peer domain.Peer, msgID int) (int64, bool, error) {
	if msgID <= 0 || msgID > domain.MaxMessageBoxID {
		return 0, false, nil
	}
	switch peer.Type {
	case domain.PeerTypeChannel:
		if r.deps.Channels == nil {
			return 0, false, nil
		}
		view, err := r.deps.Channels.GetChannel(ctx, userID, peer.ID)
		if err != nil {
			return 0, false, channelInvalidErr(err)
		}
		if view.Self.Role != domain.ChannelRoleCreator && view.Self.Role != domain.ChannelRoleAdmin {
			return 0, false, tgerr400("CHAT_ADMIN_REQUIRED")
		}
		history, err := r.deps.Channels.GetMessages(ctx, userID, peer.ID, []int{msgID})
		if err != nil {
			return 0, false, channelInvalidErr(err)
		}
		for _, message := range history.Messages {
			if message.ID == msgID && message.Media != nil && message.Media.Poll != nil {
				return message.Media.Poll.ID, true, nil
			}
		}
		return 0, false, nil
	case domain.PeerTypeUser:
		if r.deps.Messages == nil {
			return 0, false, nil
		}
		list, err := r.deps.Messages.GetMessages(ctx, userID, []int{msgID})
		if err != nil {
			return 0, false, internalErr()
		}
		for _, message := range list.Messages {
			if message.ID != msgID || message.Peer != peer || message.Media == nil || message.Media.Poll == nil {
				continue
			}
			pollID := message.Media.Poll.ID
			if message.From.Type == domain.PeerTypeUser && message.From.ID == userID {
				return pollID, true, nil
			}
			if r.deps.Polls != nil {
				if def, found, err := r.deps.Polls.GetPollDefinition(ctx, pollID); err == nil && found && def.CreatorUserID == userID {
					return pollID, true, nil
				}
			}
			return 0, false, nil
		}
		return 0, false, nil
	default:
		return 0, false, nil
	}
}

func (r *Router) onStatsGetPollStats(ctx context.Context, req *tg.StatsGetPollStatsRequest) (*tg.StatsPollStats, error) {
	if req.MsgID <= 0 || req.MsgID > domain.MaxMessageBoxID {
		return nil, messageIDInvalidErr()
	}
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	peer, err := r.checkedDomainPeerFromInputPeer(ctx, userID, req.Peer)
	if err != nil {
		return nil, err
	}
	pollID, allowed, err := r.authorizePollStats(ctx, userID, peer, req.MsgID)
	if err != nil {
		return nil, err
	}
	if !allowed || pollID == 0 {
		if peer.Type == domain.PeerTypeChannel {
			return nil, tgerr400("CHAT_ADMIN_REQUIRED")
		}
		return nil, messageIDInvalidErr()
	}
	date, votes := int(r.clock.Now().Unix())-1, 0
	// The initial response keeps the lightweight message-results fallback only
	// when the durable poll event ledger is unavailable.
	if r.deps.Messages != nil && peer.Type == domain.PeerTypeUser {
		if list, loadErr := r.deps.Messages.GetMessages(ctx, userID, []int{req.MsgID}); loadErr == nil {
			for _, message := range list.Messages {
				if message.ID == req.MsgID && message.Peer == peer && message.Media != nil && message.Media.Poll != nil {
					date = message.Date
					if message.Media.Poll.Results != nil {
						votes = message.Media.Poll.Results.TotalVoters
					}
					break
				}
			}
		}
	}
	period := r.statsPeriod()
	claim := statsGraphTokenClaim{
		Kind: statsTokenKindPoll, ViewerUserID: userID,
		PeerType: string(peer.Type), PeerID: peer.ID, MessageID: req.MsgID, PollID: pollID,
		Dark: req.Dark, MinDate: period.MinDate, MaxDate: period.MaxDate,
	}
	if r.deps.Polls != nil {
		if service, ok := r.deps.Polls.(pollStatsService); ok {
			stats, loadErr := service.GetStats(ctx, domain.PollStatsRequest{PollID: pollID, Period: period})
			if loadErr != nil {
				return nil, statsServiceErr(loadErr)
			}
			return &tg.StatsPollStats{VotesGraph: r.pollGraph(claim.withGraph("poll_votes"), stats)}, nil
		}
	}
	now := int(r.clock.Now().Unix())
	if date <= 0 || date >= now {
		date = now - 1
	}
	days := []domain.ChannelStatsDay{{Date: statsDayStart(date)}, {Date: statsDayStart(now)}}
	days[len(days)-1].Votes = votes
	emptyClaim := claim
	emptyClaim.MinDate, emptyClaim.MaxDate = 0, 0
	emptyClaim.Kind = ""
	return &tg.StatsPollStats{VotesGraph: r.pollGraph(emptyClaim.withGraph("poll_votes"), domain.PollStats{Days: days})}, nil
}

func (r *Router) statsChannelView(ctx context.Context, input tg.InputChannelClass) (domain.ChannelView, error) {
	_, view, err := r.channelView(ctx, input)
	if err != nil {
		return domain.ChannelView{}, err
	}
	if view.Self.Role != domain.ChannelRoleCreator && view.Self.Role != domain.ChannelRoleAdmin {
		return domain.ChannelView{}, tgerr400("CHAT_ADMIN_REQUIRED")
	}
	return view, nil
}

// Graph palettes. The light palette keeps the historical hex colors; dark is
// chosen from the explicit request dark flag (or the signed token's dark bit).
var statsGraphColors = [...]string{
	"#4A90E2", "#50E3C2", "#F5A623", "#D0021B", "#9013FE", "#7ED321", "#B8E986", "#BD10E0",
}

var statsGraphColorsDark = [...]string{
	"#5CA5F2", "#4FD1C5", "#F6AD55", "#FC8181", "#B794F4", "#68D391", "#9AE6B4", "#D6BCFA",
}

func statsGraphPalette(dark bool) []string {
	if dark {
		return statsGraphColorsDark[:]
	}
	return statsGraphColors[:]
}

type statsGraphShape string

const (
	statsGraphShapeLine       statsGraphShape = "line"
	statsGraphShapeBar        statsGraphShape = "bar"
	statsGraphShapeStackedBar statsGraphShape = "stacked_bar"
	statsGraphShapePie        statsGraphShape = "pie"
)

func statsGraphShapeType(shape statsGraphShape) (typ string, stacked, percentage bool) {
	switch shape {
	case statsGraphShapeBar:
		return "bar", false, false
	case statsGraphShapeStackedBar:
		return "bar", true, false
	case statsGraphShapePie:
		// Official clients render a pie chart from a percentage area graph.
		return "area", false, true
	default:
		return "line", false, false
	}
}

type statsGraphSeries struct {
	Key   string
	Label string
	Color string
	Value func(domain.ChannelStatsDay) int
}

type statsGraphValueSeries struct {
	Key    string
	Label  string
	Color  string
	Values []int
}

type statsGraphJSON struct {
	Columns    [][]any           `json:"columns"`
	Types      map[string]string `json:"types"`
	Names      map[string]string `json:"names"`
	Colors     map[string]string `json:"colors"`
	Stacked    bool              `json:"stacked,omitempty"`
	Percentage bool              `json:"percentage,omitempty"`
}

func buildStatsGraphJSON(shape statsGraphShape, dark bool, x []any, series []statsGraphValueSeries) statsGraphJSON {
	palette := statsGraphPalette(dark)
	typ, stacked, percentage := statsGraphShapeType(shape)
	graph := statsGraphJSON{
		Columns:    make([][]any, 0, len(series)+1),
		Types:      map[string]string{"x": "x"},
		Names:      make(map[string]string, len(series)),
		Colors:     make(map[string]string, len(series)),
		Stacked:    stacked,
		Percentage: percentage,
	}
	if len(x) == 0 {
		x = []any{"x"}
	}
	graph.Columns = append(graph.Columns, x)
	for i, item := range series {
		key := "y" + strconv.Itoa(i)
		column := make([]any, 1, len(item.Values)+1)
		column[0] = key
		for _, value := range item.Values {
			column = append(column, value)
		}
		graph.Columns = append(graph.Columns, column)
		graph.Types[key] = typ
		label := item.Label
		if label == "" {
			label = item.Key
		}
		graph.Names[key] = label
		color := item.Color
		if color == "" {
			color = palette[i%len(palette)]
		}
		graph.Colors[key] = color
	}
	return graph
}

func statsDaysX(days []domain.ChannelStatsDay) []any {
	x := make([]any, 1, len(days)+1)
	x[0] = "x"
	for _, day := range days {
		x = append(x, int64(day.Date)*1000)
	}
	return x
}

func statsHoursX(period domain.StatsPeriod) []any {
	base := int64(statsDayStart(period.MinDate)) * 1000
	x := make([]any, 1, 25)
	x[0] = "x"
	for hour := 0; hour < 24; hour++ {
		x = append(x, base+int64(hour)*3600*1000)
	}
	return x
}

func statsWeekdaysX(period domain.StatsPeriod) []any {
	start := statsDayStart(period.MinDate)
	// Weekday buckets are indexed Sunday=0..Saturday=6; anchor x timestamps to
	// the Sunday of the week containing the period start so labels align.
	weekday := (start/86400 + 4) % 7
	if weekday < 0 {
		weekday += 7
	}
	base := int64(start-weekday*86400) * 1000
	x := make([]any, 1, 8)
	x[0] = "x"
	for day := 0; day < 7; day++ {
		x = append(x, base+int64(day)*86400*1000)
	}
	return x
}

func statsGraphValueSeriesFromDays(days []domain.ChannelStatsDay, series []statsGraphSeries) []statsGraphValueSeries {
	out := make([]statsGraphValueSeries, 0, len(series))
	for _, item := range series {
		values := make([]int, 0, len(days))
		for _, day := range days {
			values = append(values, item.Value(day))
		}
		out = append(out, statsGraphValueSeries{
			Key: item.Key, Label: item.Label, Color: item.Color, Values: values,
		})
	}
	return out
}

func statsDayStart(date int) int {
	if date <= 0 {
		return 0
	}
	return date - date%86400
}

func (r *Router) statsGraphClass(claim statsGraphTokenClaim, shape statsGraphShape, x []any, series []statsGraphValueSeries) tg.StatsGraphClass {
	graph := buildStatsGraphJSON(shape, claim.Dark, x, series)
	data, err := json.Marshal(graph)
	if err != nil {
		return statsGraphError("GRAPH_SERIALIZATION_FAILED")
	}
	return r.statsGraphFromJSON(claim, string(data))
}

func (r *Router) statsGraphFromJSON(claim statsGraphTokenClaim, data string) tg.StatsGraphClass {
	out := &tg.StatsGraph{JSON: tg.DataJSON{Data: data}}
	if claim.Graph != "" && claim.Kind != "" {
		if token := r.signStatsGraphToken(claim, int(r.clock.Now().Unix())+statsGraphTokenTTLSeconds); token != "" {
			out.SetZoomToken(token)
		}
	}
	return out
}

func statsGraphCacheKey(claim statsGraphTokenClaim) string {
	payload, err := json.Marshal(struct {
		Version int                  `json:"v"`
		Claim   statsGraphTokenClaim `json:"c"`
	}{Version: statsGraphTokenVersion, Claim: claim})
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(payload)
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

type statsGraphCacheMetrics interface {
	StatsGraphCacheLookup(hit bool)
	StatsGraphCacheStore(err error)
}

func (r *Router) statsGraphCacheMetrics() statsGraphCacheMetrics {
	if metrics, ok := r.deps.Metrics.(statsGraphCacheMetrics); ok {
		return metrics
	}
	return nil
}

func (r *Router) cachedStatsGraph(ctx context.Context, claim statsGraphTokenClaim, now int) (tg.StatsGraphClass, bool) {
	if r.deps.StatsGraphCache == nil {
		return nil, false
	}
	key := statsGraphCacheKey(claim)
	if key == "" {
		return nil, false
	}
	data, ok, err := r.deps.StatsGraphCache.GetStatsGraphCache(ctx, key, now)
	if err != nil || !ok || strings.TrimSpace(data) == "" {
		if metrics := r.statsGraphCacheMetrics(); metrics != nil {
			metrics.StatsGraphCacheLookup(false)
		}
		return nil, false
	}
	if metrics := r.statsGraphCacheMetrics(); metrics != nil {
		metrics.StatsGraphCacheLookup(true)
	}
	return r.statsGraphFromJSON(claim, data), true
}

func (r *Router) storeStatsGraphCache(ctx context.Context, claim statsGraphTokenClaim, graph tg.StatsGraphClass, now int) {
	if r.deps.StatsGraphCache == nil {
		return
	}
	rendered, ok := graph.(*tg.StatsGraph)
	if !ok || strings.TrimSpace(rendered.JSON.Data) == "" {
		return
	}
	key := statsGraphCacheKey(claim)
	if key == "" {
		return
	}
	err := r.deps.StatsGraphCache.PutStatsGraphCache(ctx, key, rendered.JSON.Data, now+statsGraphCacheTTLSeconds)
	if metrics := r.statsGraphCacheMetrics(); metrics != nil {
		metrics.StatsGraphCacheStore(err)
	}
}

func (r *Router) statsGraphForDays(claim statsGraphTokenClaim, shape statsGraphShape, days []domain.ChannelStatsDay, series []statsGraphSeries) tg.StatsGraphClass {
	return r.statsGraphClass(claim, shape, statsDaysX(days), statsGraphValueSeriesFromDays(days, series))
}

func (r *Router) statsPieGraph(claim statsGraphTokenClaim, labels []string, series []statsGraphValueSeries) tg.StatsGraphClass {
	x := make([]any, 1, len(labels)+1)
	x[0] = "x"
	for _, label := range labels {
		x = append(x, label)
	}
	return r.statsGraphClass(claim, statsGraphShapePie, x, series)
}

func (r *Router) statsEmotionGraph(
	claim statsGraphTokenClaim,
	days []domain.ChannelStatsDay,
	byReaction func(domain.ChannelStatsDay) []domain.StatsReactionCount,
	total func(domain.ChannelStatsDay) int,
) tg.StatsGraphClass {
	labels := map[domain.StatsReactionEmotion]string{
		domain.StatsReactionEmotionPositive: "Positive",
		domain.StatsReactionEmotionNegative: "Negative",
		domain.StatsReactionEmotionOther:    "Other",
	}
	perDay := make([]map[domain.StatsReactionEmotion]int, 0, len(days))
	for _, day := range days {
		counts := domain.AggregateReactionEmotions(byReaction(day))
		sum := 0
		for _, emotion := range domain.StatsReactionEmotionOrder {
			sum += counts[emotion]
		}
		if extra := total(day) - sum; extra > 0 {
			counts[domain.StatsReactionEmotionOther] += extra
		}
		perDay = append(perDay, counts)
	}
	series := make([]statsGraphValueSeries, 0, len(domain.StatsReactionEmotionOrder))
	for _, emotion := range domain.StatsReactionEmotionOrder {
		values := make([]int, 0, len(days))
		for _, counts := range perDay {
			values = append(values, counts[emotion])
		}
		series = append(series, statsGraphValueSeries{
			Key: string(emotion), Label: labels[emotion], Values: values,
		})
	}
	return r.statsGraphClass(claim, statsGraphShapeStackedBar, statsDaysX(days), series)
}

func (r *Router) statsReactionEmotionGraph(claim statsGraphTokenClaim, days []domain.ChannelStatsDay) tg.StatsGraphClass {
	return r.statsEmotionGraph(claim, days,
		func(day domain.ChannelStatsDay) []domain.StatsReactionCount { return day.ByReaction },
		func(day domain.ChannelStatsDay) int { return day.Reactions },
	)
}

func (r *Router) statsStoryReactionEmotionGraph(claim statsGraphTokenClaim, days []domain.ChannelStatsDay) tg.StatsGraphClass {
	return r.statsEmotionGraph(claim, days,
		func(day domain.ChannelStatsDay) []domain.StatsReactionCount { return day.StoryByReaction },
		func(day domain.ChannelStatsDay) int { return day.StoryReactions },
	)
}

func (r *Router) statsInteractionsGraph(claim statsGraphTokenClaim, stats domain.ChannelStats) tg.StatsGraphClass {
	return r.statsGraphForDays(claim, statsGraphShapeLine, stats.Days, []statsGraphSeries{
		{Key: "views", Label: "Views", Value: func(day domain.ChannelStatsDay) int { return day.Views }},
		{Key: "shares", Label: "Shares", Value: func(day domain.ChannelStatsDay) int { return day.Shares }},
		{Key: "reactions", Label: "Reactions", Value: func(day domain.ChannelStatsDay) int { return day.Reactions }},
	})
}

func (r *Router) statsStoryInteractionsGraph(claim statsGraphTokenClaim, stats domain.ChannelStats) tg.StatsGraphClass {
	return r.statsGraphForDays(claim, statsGraphShapeLine, stats.Days, []statsGraphSeries{
		{Key: "story_views", Label: "Views", Value: func(day domain.ChannelStatsDay) int { return day.StoryViews }},
		{Key: "story_shares", Label: "Shares", Value: func(day domain.ChannelStatsDay) int { return day.StoryShares }},
	})
}

func (r *Router) statsTopHoursGraph(claim statsGraphTokenClaim, period domain.StatsPeriod, label string, hours []int) tg.StatsGraphClass {
	if len(hours) != 24 {
		normalized := make([]int, 24)
		copy(normalized, hours)
		hours = normalized
	}
	return r.statsGraphClass(claim, statsGraphShapeBar, statsHoursX(period), []statsGraphValueSeries{
		{Key: "activity", Label: label, Values: hours},
	})
}

func (r *Router) statsNewMembersBySourceGraph(claim statsGraphTokenClaim, stats domain.ChannelStats) tg.StatsGraphClass {
	present := make(map[domain.ChannelMemberSource]struct{})
	for _, day := range stats.Days {
		for _, item := range day.NewSources {
			if item.Count > 0 {
				present[domain.NormalizeChannelMemberSource(item.Source)] = struct{}{}
			}
		}
	}
	order := make([]domain.ChannelMemberSource, 0, len(present))
	for _, source := range domain.ChannelMemberSourceOrder {
		if _, ok := present[source]; ok {
			order = append(order, source)
		}
	}
	if len(order) == 0 {
		values := make([]int, len(stats.Days))
		return r.statsGraphClass(claim, statsGraphShapeStackedBar, statsDaysX(stats.Days), []statsGraphValueSeries{{
			Key: string(domain.ChannelMemberSourceOther), Label: "Other", Values: values,
		}})
	}
	series := make([]statsGraphValueSeries, 0, len(order))
	for _, source := range order {
		values := make([]int, 0, len(stats.Days))
		for _, day := range stats.Days {
			count := 0
			for _, item := range day.NewSources {
				if domain.NormalizeChannelMemberSource(item.Source) == source {
					count += item.Count
				}
			}
			values = append(values, count)
		}
		series = append(series, statsGraphValueSeries{
			Key: string(source), Label: statsMemberSourceLabel(source), Values: values,
		})
	}
	return r.statsGraphClass(claim, statsGraphShapeStackedBar, statsDaysX(stats.Days), series)
}

func (r *Router) statsViewsBySourceGraph(claim statsGraphTokenClaim, stats domain.ChannelStats) tg.StatsGraphClass {
	present := make(map[domain.ChannelMessageViewSource]struct{})
	for _, day := range stats.Days {
		for _, item := range day.ViewSources {
			if item.Count > 0 {
				present[domain.NormalizeChannelMessageViewSource(item.Source)] = struct{}{}
			}
		}
	}
	order := make([]domain.ChannelMessageViewSource, 0, len(present))
	for _, source := range domain.ChannelMessageViewSourceOrder {
		if _, ok := present[source]; ok {
			order = append(order, source)
		}
	}
	if len(order) == 0 {
		values := make([]int, len(stats.Days))
		return r.statsGraphClass(claim, statsGraphShapeStackedBar, statsDaysX(stats.Days), []statsGraphValueSeries{{
			Key: string(domain.ChannelMessageViewSourceOther), Label: "Other", Values: values,
		}})
	}
	series := make([]statsGraphValueSeries, 0, len(order))
	for _, source := range order {
		values := make([]int, 0, len(stats.Days))
		for _, day := range stats.Days {
			count := 0
			for _, item := range day.ViewSources {
				if domain.NormalizeChannelMessageViewSource(item.Source) == source {
					count += item.Count
				}
			}
			values = append(values, count)
		}
		series = append(series, statsGraphValueSeries{
			Key: string(source), Label: statsViewSourceLabel(source), Values: values,
		})
	}
	return r.statsGraphClass(claim, statsGraphShapeStackedBar, statsDaysX(stats.Days), series)
}

func statsViewSourceLabel(source domain.ChannelMessageViewSource) string {
	switch source {
	case domain.ChannelMessageViewSourceChannelHistory:
		return "Channel history"
	case domain.ChannelMessageViewSourceSearch:
		return "Search"
	case domain.ChannelMessageViewSourcePublicPreview:
		return "Public preview"
	case domain.ChannelMessageViewSourceForward:
		return "Forward"
	case domain.ChannelMessageViewSourceStory:
		return "Story"
	case domain.ChannelMessageViewSourceOther:
		return "Other"
	default:
		return "Unknown"
	}
}

func statsMemberSourceLabel(source domain.ChannelMemberSource) string {
	switch source {
	case domain.ChannelMemberSourceSearch:
		return "Search"
	case domain.ChannelMemberSourceInviteLink:
		return "Invite link"
	case domain.ChannelMemberSourceJoinRequest:
		return "Join request"
	case domain.ChannelMemberSourceAdminAdd:
		return "Admin add"
	case domain.ChannelMemberSourceImport:
		return "Import"
	case domain.ChannelMemberSourceOther:
		return "Other"
	default:
		return "Unknown"
	}
}

func (r *Router) statsLanguagesGraph(claim statsGraphTokenClaim, stats domain.ChannelStats) tg.StatsGraphClass {
	labels := make([]string, 0, len(stats.Languages))
	values := make([]int, 0, len(stats.Languages))
	for _, item := range stats.Languages {
		labels = append(labels, item.Language)
		values = append(values, item.Count)
	}
	return r.statsPieGraph(claim, labels, []statsGraphValueSeries{{
		Key: "followers", Label: "Followers", Values: values,
	}})
}

func (r *Router) statsWeekdaysGraph(claim statsGraphTokenClaim, period domain.StatsPeriod, weekdays []int) tg.StatsGraphClass {
	if len(weekdays) != 7 {
		normalized := make([]int, 7)
		copy(normalized, weekdays)
		weekdays = normalized
	}
	return r.statsGraphClass(claim, statsGraphShapeBar, statsWeekdaysX(period), []statsGraphValueSeries{
		{Key: "messages", Label: "Messages", Values: weekdays},
	})
}

func (r *Router) statsMessagesKindsGraph(claim statsGraphTokenClaim, stats domain.ChannelStats) tg.StatsGraphClass {
	present := make(map[string]struct{})
	for _, day := range stats.Days {
		for _, item := range day.MessageKinds {
			if item.Count > 0 {
				present[item.Kind] = struct{}{}
			}
		}
	}
	order := make([]string, 0, len(present))
	seen := make(map[string]struct{})
	for _, kind := range domain.ChannelStatsMessageKindOrder {
		if _, ok := present[kind]; ok {
			order = append(order, kind)
			seen[kind] = struct{}{}
		}
	}
	var extras []string
	for kind := range present {
		if _, ok := seen[kind]; !ok {
			extras = append(extras, kind)
		}
	}
	sort.Strings(extras)
	order = append(order, extras...)
	if len(order) == 0 {
		values := make([]int, 0, len(stats.Days))
		for _, day := range stats.Days {
			values = append(values, day.Messages)
		}
		return r.statsGraphClass(claim, statsGraphShapeStackedBar, statsDaysX(stats.Days), []statsGraphValueSeries{
			{Key: "messages", Label: "Messages", Values: values},
		})
	}
	series := make([]statsGraphValueSeries, 0, len(order))
	for _, kind := range order {
		values := make([]int, 0, len(stats.Days))
		for _, day := range stats.Days {
			count := 0
			for _, item := range day.MessageKinds {
				if item.Kind == kind {
					count = item.Count
					break
				}
			}
			values = append(values, count)
		}
		series = append(series, statsGraphValueSeries{
			Key: kind, Label: statsMessageKindLabel(kind), Values: values,
		})
	}
	return r.statsGraphClass(claim, statsGraphShapeStackedBar, statsDaysX(stats.Days), series)
}

func statsMessageKindLabel(kind string) string {
	switch kind {
	case "text":
		return "Text"
	case "photo":
		return "Photo"
	case "video":
		return "Video"
	case "round_video":
		return "Video messages"
	case "gif":
		return "GIF"
	case "music":
		return "Music"
	case "voice":
		return "Voice"
	case "file":
		return "Files"
	case "poll":
		return "Polls"
	case "story":
		return "Stories"
	case "sticker":
		return "Stickers"
	case "service":
		return "Service messages"
	default:
		return "Other media"
	}
}

func (r *Router) statsActionsGraph(claim statsGraphTokenClaim, stats domain.ChannelStats) tg.StatsGraphClass {
	deleted := make([]int, 0, len(stats.Days))
	edited := make([]int, 0, len(stats.Days))
	blocked := make([]int, 0, len(stats.Days))
	for _, day := range stats.Days {
		deleted = append(deleted, day.ActionsDeleted)
		edited = append(edited, day.ActionsEdited)
		blocked = append(blocked, day.ActionsBlocked)
	}
	return r.statsGraphClass(claim, statsGraphShapeStackedBar, statsDaysX(stats.Days), []statsGraphValueSeries{
		{Key: "deleted", Label: "Deleted messages", Values: deleted},
		{Key: "edited", Label: "Edited messages", Values: edited},
		{Key: "blocked", Label: "Blocked users", Values: blocked},
	})
}

func (r *Router) statsPeriod() domain.StatsPeriod {
	// Official channel statistics cover the last seven complete UTC days. Ending
	// the range at the current UTC-day boundary keeps the half-open period aligned
	// to the daily rollup keys so the fast path is actually reachable.
	maxDate := int(r.clock.Now().Unix())
	maxDate -= maxDate % 86400
	if maxDate <= 7*86400 {
		maxDate = 7*86400 + 86400
	}
	return domain.StatsPeriod{MinDate: maxDate - 7*86400, MaxDate: maxDate}
}

func tgStatsPeriod(period domain.StatsPeriod) tg.StatsDateRangeDays {
	return tg.StatsDateRangeDays{MinDate: period.MinDate, MaxDate: period.MaxDate}
}

func tgStatsValue(value domain.StatsValueAndPrev) tg.StatsAbsValueAndPrev {
	return tg.StatsAbsValueAndPrev{Current: value.Current, Previous: value.Previous}
}

func (r *Router) broadcastGraph(claim statsGraphTokenClaim, stats domain.ChannelStats) tg.StatsGraphClass {
	switch claim.Graph {
	case "growth":
		return r.statsGraphForDays(claim, statsGraphShapeLine, stats.Days, []statsGraphSeries{{
			Key: "members", Label: "Followers", Value: func(day domain.ChannelStatsDay) int { return day.Members },
		}})
	case "followers":
		return r.statsGraphForDays(claim, statsGraphShapeLine, stats.Days, []statsGraphSeries{{
			Key: "new_members", Label: "New followers", Value: func(day domain.ChannelStatsDay) int { return day.NewMembers },
		}})
	case "top_hours":
		return r.statsTopHoursGraph(claim, stats.Period, "Views", stats.TopHours)
	case "interactions":
		return r.statsInteractionsGraph(claim, stats)
	case "reactions_by_emotion":
		return r.statsReactionEmotionGraph(claim, stats.Days)
	case "story_interactions":
		return r.statsStoryInteractionsGraph(claim, stats)
	case "story_reactions_by_emotion":
		return r.statsStoryReactionEmotionGraph(claim, stats.Days)
	case "followers_by_source":
		return r.statsNewMembersBySourceGraph(claim, stats)
	case "languages":
		return r.statsLanguagesGraph(claim, stats)
	case "mute":
		if !stats.MuteHistoryComplete {
			return statsGraphError("GRAPH_NOT_AVAILABLE")
		}
		return r.statsGraphForDays(claim, statsGraphShapeLine, stats.Days, []statsGraphSeries{{
			Key: "muted", Label: "Muted", Value: func(day domain.ChannelStatsDay) int { return day.MutedMembers },
		}})
	case "views_by_source":
		return r.statsViewsBySourceGraph(claim, stats)
	default:
		return nil
	}
}

func (r *Router) tgBroadcastStats(viewerUserID int64, dark bool, stats domain.ChannelStats) *tg.StatsBroadcastStats {
	claim := statsGraphTokenClaim{
		Kind: statsTokenKindBroadcast, ViewerUserID: viewerUserID, ChannelID: stats.Channel.ID,
		Dark: dark, MinDate: stats.Period.MinDate, MaxDate: stats.Period.MaxDate,
	}
	recent := make([]tg.PostInteractionCountersClass, 0, len(stats.RecentPosts)+len(stats.RecentStories))
	type recentEntry struct {
		date int
		kind int
		id   int
		item tg.PostInteractionCountersClass
	}
	entries := make([]recentEntry, 0, len(stats.RecentPosts)+len(stats.RecentStories))
	for _, item := range stats.RecentPosts {
		entries = append(entries, recentEntry{date: item.Date, kind: 0, id: item.MessageID, item: &tg.PostInteractionCountersMessage{
			MsgID: item.MessageID, Views: item.Views, Forwards: item.Forwards, Reactions: item.Reactions,
		}})
	}
	for _, item := range stats.RecentStories {
		entries = append(entries, recentEntry{date: item.Date, kind: 1, id: item.StoryID, item: &tg.PostInteractionCountersStory{
			StoryID: item.StoryID, Views: item.Views, Forwards: item.Forwards, Reactions: item.Reactions,
		}})
	}
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].date != entries[j].date {
			return entries[i].date > entries[j].date
		}
		if entries[i].kind != entries[j].kind {
			return entries[i].kind < entries[j].kind
		}
		return entries[i].id > entries[j].id
	})
	for _, entry := range entries {
		recent = append(recent, entry.item)
	}
	return &tg.StatsBroadcastStats{
		Period:                       tgStatsPeriod(stats.Period),
		Followers:                    tgStatsValue(stats.Members),
		ViewsPerPost:                 tgStatsValue(stats.ViewsPerPost),
		SharesPerPost:                tgStatsValue(stats.SharesPerPost),
		ReactionsPerPost:             tgStatsValue(stats.ReactionsPerPost),
		ViewsPerStory:                tgStatsValue(stats.ViewsPerStory),
		SharesPerStory:               tgStatsValue(stats.SharesPerStory),
		ReactionsPerStory:            tgStatsValue(stats.ReactionsPerStory),
		EnabledNotifications:         tg.StatsPercentValue{Part: stats.EnabledNotifications.Part, Total: stats.EnabledNotifications.Total},
		GrowthGraph:                  r.broadcastGraph(claim.withGraph("growth"), stats),
		FollowersGraph:               r.broadcastGraph(claim.withGraph("followers"), stats),
		MuteGraph:                    r.broadcastGraph(claim.withGraph("mute"), stats),
		TopHoursGraph:                r.broadcastGraph(claim.withGraph("top_hours"), stats),
		InteractionsGraph:            r.broadcastGraph(claim.withGraph("interactions"), stats),
		IvInteractionsGraph:          statsGraphUnavailable(),
		ViewsBySourceGraph:           r.broadcastGraph(claim.withGraph("views_by_source"), stats),
		NewFollowersBySourceGraph:    r.broadcastGraph(claim.withGraph("followers_by_source"), stats),
		LanguagesGraph:               r.broadcastGraph(claim.withGraph("languages"), stats),
		ReactionsByEmotionGraph:      r.broadcastGraph(claim.withGraph("reactions_by_emotion"), stats),
		StoryInteractionsGraph:       r.broadcastGraph(claim.withGraph("story_interactions"), stats),
		StoryReactionsByEmotionGraph: r.broadcastGraph(claim.withGraph("story_reactions_by_emotion"), stats),
		RecentPostsInteractions:      recent,
	}
}

func (r *Router) megagroupGraph(claim statsGraphTokenClaim, stats domain.ChannelStats) tg.StatsGraphClass {
	switch claim.Graph {
	case "growth":
		return r.statsGraphForDays(claim, statsGraphShapeLine, stats.Days, []statsGraphSeries{{
			Key: "members", Label: "Members", Value: func(day domain.ChannelStatsDay) int { return day.Members },
		}})
	case "members":
		return r.statsGraphForDays(claim, statsGraphShapeLine, stats.Days, []statsGraphSeries{{
			Key: "new_members", Label: "New members", Value: func(day domain.ChannelStatsDay) int { return day.NewMembers },
		}})
	case "messages":
		return r.statsMessagesKindsGraph(claim, stats)
	case "actions":
		return r.statsActionsGraph(claim, stats)
	case "top_hours":
		return r.statsTopHoursGraph(claim, stats.Period, "Messages", stats.TopHours)
	case "weekdays":
		return r.statsWeekdaysGraph(claim, stats.Period, stats.Weekdays)
	case "members_by_source":
		return r.statsNewMembersBySourceGraph(claim, stats)
	case "languages":
		return r.statsLanguagesGraph(claim, stats)
	default:
		return nil
	}
}

func (r *Router) tgMegagroupStats(ctx context.Context, viewerUserID int64, dark bool, stats domain.ChannelStats) *tg.StatsMegagroupStats {
	claim := statsGraphTokenClaim{
		Kind: statsTokenKindMegagroup, ViewerUserID: viewerUserID, ChannelID: stats.Channel.ID,
		Dark: dark, MinDate: stats.Period.MinDate, MaxDate: stats.Period.MaxDate,
	}
	userIDSet := make(map[int64]struct{})
	topPosters := make([]tg.StatsGroupTopPoster, 0, len(stats.TopPosters))
	for _, item := range stats.TopPosters {
		userIDSet[item.UserID] = struct{}{}
		topPosters = append(topPosters, tg.StatsGroupTopPoster{UserID: item.UserID, Messages: item.Messages, AvgChars: item.AvgChars})
	}
	topAdmins := make([]tg.StatsGroupTopAdmin, 0, len(stats.TopAdmins))
	for _, item := range stats.TopAdmins {
		userIDSet[item.UserID] = struct{}{}
		topAdmins = append(topAdmins, tg.StatsGroupTopAdmin{UserID: item.UserID, Deleted: item.Deleted, Kicked: item.Kicked, Banned: item.Banned})
	}
	topInviters := make([]tg.StatsGroupTopInviter, 0, len(stats.TopInviters))
	for _, item := range stats.TopInviters {
		userIDSet[item.UserID] = struct{}{}
		topInviters = append(topInviters, tg.StatsGroupTopInviter{UserID: item.UserID, Invitations: item.Invitations})
	}
	userIDs := make([]int64, 0, len(userIDSet))
	for id := range userIDSet {
		if id != 0 {
			userIDs = append(userIDs, id)
		}
	}
	sort.Slice(userIDs, func(i, j int) bool { return userIDs[i] < userIDs[j] })
	users := tgUsersForViewer(viewerUserID, r.domainUsersForIDs(ctx, viewerUserID, userIDs))
	out := &tg.StatsMegagroupStats{
		Period:                  tgStatsPeriod(stats.Period),
		Members:                 tgStatsValue(stats.Members),
		Messages:                tgStatsValue(stats.Messages),
		Viewers:                 tgStatsValue(stats.Viewers),
		Posters:                 tgStatsValue(stats.Posters),
		GrowthGraph:             r.megagroupGraph(claim.withGraph("growth"), stats),
		MembersGraph:            r.megagroupGraph(claim.withGraph("members"), stats),
		NewMembersBySourceGraph: r.megagroupGraph(claim.withGraph("members_by_source"), stats),
		LanguagesGraph:          r.megagroupGraph(claim.withGraph("languages"), stats),
		MessagesGraph:           r.megagroupGraph(claim.withGraph("messages"), stats),
		ActionsGraph:            r.megagroupGraph(claim.withGraph("actions"), stats),
		TopHoursGraph:           r.megagroupGraph(claim.withGraph("top_hours"), stats),
		WeekdaysGraph:           r.megagroupGraph(claim.withGraph("weekdays"), stats),
		TopPosters:              topPosters,
		TopAdmins:               topAdmins,
		TopInviters:             topInviters,
		Users:                   users,
	}
	r.applyPeerReadModels(ctx, viewerUserID, out.Users, nil)
	return out
}

func (r *Router) messageGraph(claim statsGraphTokenClaim, stats domain.ChannelMessageStats) tg.StatsGraphClass {
	switch claim.Graph {
	case "message_reactions":
		return r.statsReactionEmotionGraph(claim, stats.Days)
	default:
		return r.statsGraphForDays(claim, statsGraphShapeLine, stats.Days, []statsGraphSeries{{
			Key: "views", Label: "Views", Value: func(day domain.ChannelStatsDay) int { return day.Views },
		}})
	}
}

func (r *Router) storyGraph(claim statsGraphTokenClaim, stats domain.StoryStats) tg.StatsGraphClass {
	switch claim.Graph {
	case "story_reactions":
		return r.statsReactionEmotionGraph(claim, stats.Days)
	default:
		return r.statsGraphForDays(claim, statsGraphShapeLine, stats.Days, []statsGraphSeries{
			{Key: "views", Label: "Views", Value: func(day domain.ChannelStatsDay) int { return day.Views }},
			{Key: "shares", Label: "Shares", Value: func(day domain.ChannelStatsDay) int { return day.Shares }},
		})
	}
}

func (r *Router) pollGraph(claim statsGraphTokenClaim, stats domain.PollStats) tg.StatsGraphClass {
	return r.statsGraphForDays(claim, statsGraphShapeLine, stats.Days, []statsGraphSeries{{
		Key: "votes", Label: "Votes", Value: func(day domain.ChannelStatsDay) int { return day.Votes },
	}})
}

func statsGraphUnavailable() tg.StatsGraphClass {
	return statsGraphError("GRAPH_NOT_AVAILABLE")
}

func statsServiceErr(err error) error {
	switch {
	case errors.Is(err, domain.ErrMessageIDInvalid):
		return messageIDInvalidErr()
	case errors.Is(err, domain.ErrStatsOffsetInvalid):
		return tgerr400("OFFSET_INVALID")
	default:
		return channelInvalidErr(err)
	}
}

func emptyStatsPublicForwards() *tg.StatsPublicForwards {
	return &tg.StatsPublicForwards{
		Count:    0,
		Forwards: []tg.PublicForwardClass{},
		Chats:    []tg.ChatClass{},
		Users:    []tg.UserClass{},
	}
}

func (r *Router) tgStatsPublicForwards(ctx context.Context, viewerUserID int64, list domain.StoryPublicForwardList) *tg.StatsPublicForwards {
	users := r.domainUsersForIDs(ctx, viewerUserID, storyViewUserIDs(list.Forwards))
	peerUsers, peerChannels := r.storyPeerObjects(ctx, viewerUserID, storyViewPeers(list.Forwards))
	users = mergeDomainUsers(users, peerUsers...)
	out := &tg.StatsPublicForwards{
		Count:    list.Count,
		Forwards: tgPublicForwardItems(viewerUserID, list.Forwards),
		Chats:    tgChannels(viewerUserID, peerChannels),
		Users:    tgUsersForViewer(viewerUserID, users),
	}
	if list.NextOffset != "" {
		out.SetNextOffset(list.NextOffset)
	}
	r.applyPeerReadModels(ctx, viewerUserID, out.Users, out.Chats)
	return out
}

func tgPublicForwardItems(viewerUserID int64, views []domain.StoryView) []tg.PublicForwardClass {
	out := make([]tg.PublicForwardClass, 0, len(views))
	for _, view := range views {
		if view.PublicForward != nil {
			msg := tgChannelMessage(viewerUserID, view.PublicForward.Message)
			if msg == nil {
				continue
			}
			out = append(out, &tg.PublicForwardMessage{Message: msg})
			continue
		}
		if view.Repost != nil {
			peer := tgPeer(view.Repost.Owner)
			if peer == nil {
				continue
			}
			out = append(out, &tg.PublicForwardStory{
				Peer:  peer,
				Story: tgStoryItem(*view.Repost),
			})
		}
	}
	return out
}

// --- Signed bounded zoom tokens -------------------------------------------

type statsTokenKind string

const (
	statsTokenKindBroadcast statsTokenKind = "broadcast"
	statsTokenKindMegagroup statsTokenKind = "megagroup"
	statsTokenKindMessage   statsTokenKind = "message"
	statsTokenKindStory     statsTokenKind = "story"
	statsTokenKindPoll      statsTokenKind = "poll"
)

type statsGraphTokenClaim struct {
	Kind         statsTokenKind `json:"k"`
	ViewerUserID int64          `json:"u"`
	ChannelID    int64          `json:"c,omitempty"`
	PeerType     string         `json:"pt,omitempty"`
	PeerID       int64          `json:"pid,omitempty"`
	MessageID    int            `json:"m,omitempty"`
	StoryID      int            `json:"sid,omitempty"`
	PollID       int64          `json:"poll,omitempty"`
	Graph        string         `json:"g"`
	Dark         bool           `json:"d,omitempty"`
	MinDate      int            `json:"lo,omitempty"`
	MaxDate      int            `json:"hi,omitempty"`
}

func (c statsGraphTokenClaim) withGraph(graph string) statsGraphTokenClaim {
	c.Graph = graph
	return c
}

type statsGraphTokenEnvelope struct {
	Version int                  `json:"v"`
	Claim   statsGraphTokenClaim `json:"c"`
	Expires int64                `json:"e"`
}

func (r *Router) signStatsGraphToken(claim statsGraphTokenClaim, expires int) string {
	if r == nil || len(r.statsTokenSigningKey) == 0 {
		return ""
	}
	payload, err := json.Marshal(statsGraphTokenEnvelope{Version: statsGraphTokenVersion, Claim: claim, Expires: int64(expires)})
	if err != nil {
		return ""
	}
	mac := hmac.New(sha256.New, r.statsTokenSigningKey)
	mac.Write(payload)
	signature := mac.Sum(nil)
	return base64.RawURLEncoding.EncodeToString(payload) + "." + base64.RawURLEncoding.EncodeToString(signature)
}

func (r *Router) parseStatsGraphToken(token string, now int) (statsGraphTokenClaim, bool) {
	if r == nil || len(r.statsTokenSigningKey) == 0 || len(token) == 0 || len(token) > maxStatsGraphTokenLength {
		return statsGraphTokenClaim{}, false
	}
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return statsGraphTokenClaim{}, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return statsGraphTokenClaim{}, false
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return statsGraphTokenClaim{}, false
	}
	mac := hmac.New(sha256.New, r.statsTokenSigningKey)
	mac.Write(payload)
	if !hmac.Equal(signature, mac.Sum(nil)) {
		return statsGraphTokenClaim{}, false
	}
	var envelope statsGraphTokenEnvelope
	if err := json.Unmarshal(payload, &envelope); err != nil {
		return statsGraphTokenClaim{}, false
	}
	if envelope.Version != statsGraphTokenVersion || envelope.Expires <= int64(now) || envelope.Claim.ViewerUserID <= 0 || envelope.Claim.Kind == "" {
		return statsGraphTokenClaim{}, false
	}
	return envelope.Claim, true
}

func channelHistoryHasMessage(history domain.ChannelHistory, messageID int) bool {
	for _, message := range history.Messages {
		if message.ID == messageID && !message.Deleted {
			return true
		}
	}
	return false
}

func storyListHasLiveStory(list domain.StoryList, storyID int) bool {
	for _, story := range list.Stories {
		if story.ID == storyID && !story.Deleted {
			return true
		}
	}
	return false
}

func zoomStatsGraphPeriod(period domain.StatsPeriod, x int64, allowWeekdayAnchor ...bool) (domain.StatsPeriod, bool) {
	if x <= 0 {
		return domain.StatsPeriod{}, false
	}
	ts := x
	if ts >= 1_000_000_000_000 {
		ts /= 1000
	}
	lower := int64(period.MinDate)
	// The weekday graph anchors its seven bars at the Sunday of the week
	// containing period.MinDate, so accept those emitted timestamps and clamp
	// the zoom window to the actual period start.
	if len(allowWeekdayAnchor) > 0 && allowWeekdayAnchor[0] {
		lower -= 6 * 86400
	}
	if ts < lower || ts >= int64(period.MaxDate) {
		return domain.StatsPeriod{}, false
	}
	if ts < int64(period.MinDate) {
		ts = int64(period.MinDate)
	}
	dayStart := statsDayStart(int(ts))
	minDate := period.MinDate
	if dayStart > minDate {
		minDate = dayStart
	}
	maxDate := dayStart + 86400
	if maxDate > period.MaxDate {
		maxDate = period.MaxDate
	}
	if minDate >= maxDate || maxDate-minDate > domain.MaxChannelStatsDays*86400 {
		return domain.StatsPeriod{}, false
	}
	return domain.StatsPeriod{MinDate: minDate, MaxDate: maxDate}, true
}
