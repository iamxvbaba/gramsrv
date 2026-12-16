package rpc

import (
	"context"
	"encoding/hex"
	"strings"
	"unicode/utf8"

	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tgerr"
	"go.uber.org/zap"

	"telesrv/internal/domain"
)

// pollOptionsHex encodes options into a log-readable form (one hex segment per option).
func pollOptionsHex(options [][]byte) []string {
	out := make([]string, 0, len(options))
	for _, option := range options {
		out = append(out, hex.EncodeToString(option))
	}
	return out
}

// onMessagesSendVote casts a poll vote (empty options = retract the vote). The
// response must inline updateMessagePoll: TDesktop relies on it to clear
// sendingVotes, otherwise the UI sticks at pending.
func (r *Router) onMessagesSendVote(ctx context.Context, req *tg.MessagesSendVoteRequest) (tg.UpdatesClass, error) {
	if req.MsgID <= 0 || req.MsgID > domain.MaxMessageBoxID {
		return nil, messageIDInvalidErr()
	}
	if err := validatePollOptions(req.Options, true); err != nil {
		return nil, err
	}
	userID, peer, err := r.reactionPeer(ctx, req.Peer, nil)
	if err != nil {
		return nil, err
	}
	// Two-sided integration diagnostics: log the raw options received (empty =
	// retract) and the processing outcome, to pin down "vote has no effect"-type
	// problems.
	r.log.Info("sendVote received",
		zap.Int64("user_id", userID),
		zap.String("peer_type", string(peer.Type)),
		zap.Int64("peer_id", peer.ID),
		zap.Int("msg_id", req.MsgID),
		zap.Int("option_count", len(req.Options)),
		zap.Strings("options_hex", pollOptionsHex(req.Options)),
	)
	now := int(r.clock.Now().Unix())
	switch peer.Type {
	case domain.PeerTypeChannel:
		if r.deps.Channels == nil {
			return nil, messageIDInvalidErr()
		}
		res, err := r.deps.Channels.VoteMessagePoll(ctx, userID, domain.VoteChannelMessagePollRequest{
			UserID:    userID,
			ChannelID: peer.ID,
			MessageID: req.MsgID,
			Options:   req.Options,
			Date:      now,
		})
		if err != nil {
			r.log.Warn("sendVote failed", zap.Error(err), zap.Int64("user_id", userID), zap.Int("msg_id", req.MsgID))
			return nil, pollMutationErr(err)
		}
		r.logPollOutcome("sendVote applied", userID, res.PollID, res.Message.Media)
		return r.channelPollUpdates(ctx, userID, peer, req.MsgID, res, true), nil
	case domain.PeerTypeUser:
		if r.deps.Messages == nil {
			return nil, messageIDInvalidErr()
		}
		res, err := r.deps.Messages.VoteMessagePoll(ctx, userID, domain.VotePrivateMessagePollRequest{
			UserID:    userID,
			Peer:      peer,
			MessageID: req.MsgID,
			Options:   req.Options,
			Date:      now,
		})
		if err != nil {
			r.log.Warn("sendVote failed", zap.Error(err), zap.Int64("user_id", userID), zap.Int("msg_id", req.MsgID))
			return nil, pollMutationErr(err)
		}
		for _, msg := range res.Messages {
			if msg.OwnerUserID == userID {
				r.logPollOutcome("sendVote applied", userID, res.PollID, msg.Media)
			}
		}
		return r.privatePollUpdates(ctx, userID, res), nil
	default:
		return nil, peerIDInvalidErr()
	}
}

// logPollOutcome summarizes the viewer-view poll state (chosen/total votes) and
// is read paired with "sendVote received".
func (r *Router) logPollOutcome(event string, viewerUserID, pollID int64, media *domain.MessageMedia) {
	if media == nil || media.Poll == nil || media.Poll.Results == nil {
		r.log.Warn(event+" but poll results missing", zap.Int64("user_id", viewerUserID), zap.Int64("poll_id", pollID))
		return
	}
	results := media.Poll.Results
	chosen := make([]string, 0, 1)
	for _, item := range results.Voters {
		if item.Chosen {
			chosen = append(chosen, hex.EncodeToString(item.Option))
		}
	}
	r.log.Info(event,
		zap.Int64("user_id", viewerUserID),
		zap.Int64("poll_id", pollID),
		zap.Bool("closed", media.Poll.Closed),
		zap.Int("total_voters", results.TotalVoters),
		zap.Bool("viewer_voted", results.ViewerVoted),
		zap.Strings("viewer_chosen_hex", chosen),
	)
}

// onMessagesGetPollResults returns the viewer-view latest poll state
// (updateMessagePoll with an inlined poll).
func (r *Router) onMessagesGetPollResults(ctx context.Context, req *tg.MessagesGetPollResultsRequest) (tg.UpdatesClass, error) {
	if req.MsgID <= 0 || req.MsgID > domain.MaxMessageBoxID {
		return nil, messageIDInvalidErr()
	}
	userID, peer, err := r.reactionPeer(ctx, req.Peer, nil)
	if err != nil {
		return nil, err
	}
	poll, _, found := r.loadMessagePoll(ctx, userID, peer, req.MsgID)
	if !found {
		return nil, messageIDInvalidErr()
	}
	r.logPollOutcome("getPollResults", userID, poll.ID, &domain.MessageMedia{Kind: domain.MessageMediaKindPoll, Poll: poll})
	update := tgUpdateMessagePoll(peer, req.MsgID, poll)
	if update == nil {
		return nil, messageIDInvalidErr()
	}
	users, chats := r.pollUpdateRefs(ctx, userID, peer, poll, domain.Channel{})
	return &tg.Updates{
		Updates: []tg.UpdateClass{update},
		Users:   users,
		Chats:   chats,
		Date:    int(r.clock.Now().Unix()),
	}, nil
}

// onMessagesGetPollVotes lists the voters of a public poll (paginated by vote_date DESC).
func (r *Router) onMessagesGetPollVotes(ctx context.Context, req *tg.MessagesGetPollVotesRequest) (*tg.MessagesVotesList, error) {
	if req.ID <= 0 || req.ID > domain.MaxMessageBoxID {
		return nil, messageIDInvalidErr()
	}
	if req.Limit < 0 || req.Limit > maxSearchResultsLimit {
		return nil, limitInvalidErr()
	}
	option, hasOption := req.GetOption()
	if hasOption {
		if err := validatePollOption(option); err != nil {
			return nil, err
		}
	}
	offset, _ := req.GetOffset()
	if len(offset) > maxPollVotesOffsetLength {
		return nil, limitInvalidErr()
	}
	offsetDate, offsetUserID, ok := decodePollVotesOffset(offset)
	if !ok {
		return nil, limitInvalidErr()
	}
	userID, peer, err := r.reactionPeer(ctx, req.Peer, nil)
	if err != nil {
		return nil, err
	}
	if peer.Type == domain.PeerTypeChannel && r.deps.Channels != nil {
		view, err := r.deps.Channels.GetChannel(ctx, userID, peer.ID)
		if err != nil {
			return nil, channelInvalidErr(err)
		}
		if view.Channel.Broadcast && !view.Channel.Megagroup {
			return nil, tgerr.New(403, "BROADCAST_FORBIDDEN")
		}
	}
	if r.deps.Polls == nil {
		return nil, messageIDInvalidErr()
	}
	poll, _, found := r.loadMessagePoll(ctx, userID, peer, req.ID)
	if !found {
		return nil, messageIDInvalidErr()
	}
	if !poll.PublicVoters {
		return nil, pollVoteRequiredErr()
	}
	limit := req.Limit
	if limit <= 0 || limit > domain.MaxPollVotesPageLimit {
		limit = domain.MaxPollVotesPageLimit
	}
	list, err := r.deps.Polls.ListPollVotes(ctx, domain.PollVotesListRequest{
		PollID:       poll.ID,
		Option:       option,
		OffsetDate:   offsetDate,
		OffsetUserID: offsetUserID,
		Limit:        limit,
	})
	if err != nil {
		return nil, pollMutationErr(err)
	}
	votes := make([]tg.MessagePeerVoteClass, 0, len(list.Votes))
	userIDs := make([]int64, 0, len(list.Votes))
	for _, vote := range list.Votes {
		userIDs = append(userIDs, vote.UserID)
		votes = append(votes, tgMessagePeerVote(vote, option, hasOption))
	}
	out := &tg.MessagesVotesList{
		Count: list.Count,
		Votes: votes,
		Chats: r.chatsForInputPeer(ctx, userID, req.Peer),
		Users: r.tgUsersForIDs(ctx, userID, userIDs),
	}
	if list.HasMore {
		out.SetNextOffset(pollVotesNextOffset(list.Votes))
	}
	return out, nil
}

// tgMessagePeerVote emits a single voter entry; when filtering by option the
// official server uses messagePeerVoteInputOption to save bytes.
func tgMessagePeerVote(vote domain.PollVote, option []byte, filtered bool) tg.MessagePeerVoteClass {
	peer := &tg.PeerUser{UserID: vote.UserID}
	if filtered {
		return &tg.MessagePeerVoteInputOption{Peer: peer, Date: vote.Date}
	}
	if len(vote.Options) == 1 {
		return &tg.MessagePeerVote{Peer: peer, Option: vote.Options[0], Date: vote.Date}
	}
	return &tg.MessagePeerVoteMultiple{Peer: peer, Options: vote.Options, Date: vote.Date}
}

func (r *Router) onMessagesAddPollAnswer(ctx context.Context, req *tg.MessagesAddPollAnswerRequest) (tg.UpdatesClass, error) {
	if req.MsgID <= 0 || req.MsgID > domain.MaxMessageBoxID {
		return nil, messageIDInvalidErr()
	}
	if err := validatePollAnswer(req.Answer); err != nil {
		return nil, err
	}
	userID, peer, err := r.reactionPeer(ctx, req.Peer, nil)
	if err != nil {
		return nil, err
	}
	if _, err := r.requireActiveChannelPollMembership(ctx, userID, peer); err != nil {
		return nil, err
	}
	poll, _, found := r.loadMessagePoll(ctx, userID, peer, req.MsgID)
	if !found || poll == nil {
		return nil, messageIDInvalidErr()
	}
	if !poll.OpenAnswers {
		return nil, tgerr400("POLL_OPEN_ANSWERS_NOT_ALLOWED")
	}
	service, ok := r.deps.Polls.(PollOpenAnswersService)
	if !ok || r.deps.Polls == nil {
		return nil, tgerr400("POLL_OPEN_ANSWERS_NOT_ALLOWED")
	}
	def, found, err := r.deps.Polls.GetPollDefinition(ctx, poll.ID)
	if err != nil {
		return nil, pollMutationErr(err)
	}
	if !found {
		return nil, messageIDInvalidErr()
	}
	text := req.Answer.GetText()
	var option []byte
	switch answer := req.Answer.(type) {
	case *tg.PollAnswer:
		option = append([]byte(nil), answer.Option...)
	case *tg.InputPollAnswer:
		option = nextOpenPollOption(def.Options, text.Text)
	}
	if len(option) == 0 {
		return nil, pollOptionInvalidErr()
	}
	answer := domain.MessagePollAnswer{
		Text:          text.Text,
		Entities:      domainMessageEntities(text.Entities),
		Option:        option,
		AddedByUserID: userID,
	}
	now := int(r.clock.Now().Unix())
	if _, err := service.AddPollOption(ctx, poll.ID, answer, now); err != nil {
		return nil, pollMutationErr(err)
	}
	return r.pollOpenAnswerUpdates(ctx, userID, peer, req.MsgID, now), nil
}

// pollOpenAnswerUpdates rebuilds the fresh authoritative poll state after an
// open-answer mutation and fans it out to every viewer (and, for private chats,
// records durable poll events for both owners).
func (r *Router) pollOpenAnswerUpdates(ctx context.Context, userID int64, peer domain.Peer, msgID, now int) tg.UpdatesClass {
	switch peer.Type {
	case domain.PeerTypeChannel:
		if r.deps.Channels == nil {
			return tgEmptyUpdates(now)
		}
		history, err := r.deps.Channels.GetMessages(ctx, userID, peer.ID, []int{msgID})
		if err != nil {
			return tgEmptyUpdates(now)
		}
		view, err := r.deps.Channels.GetChannel(ctx, userID, peer.ID)
		if err != nil {
			return tgEmptyUpdates(now)
		}
		for _, msg := range history.Messages {
			if msg.ID != msgID || msg.Media == nil || msg.Media.Poll == nil {
				continue
			}
			res := domain.ChannelMessagePollResult{
				PollID:     msg.Media.Poll.ID,
				Channel:    view.Channel,
				Message:    msg,
				Recipients: []int64{userID, msg.SenderUserID},
			}
			return r.channelPollUpdates(ctx, userID, peer, msgID, res, true)
		}
		return tgEmptyUpdates(now)
	case domain.PeerTypeUser:
		if sides, ok := r.deps.Messages.(privatePollSidesService); ok {
			res, err := sides.GetMessagePollSides(ctx, userID, peer, msgID, now)
			if err == nil {
				return r.privatePollUpdates(ctx, userID, res)
			}
		}
		poll, _, found := r.loadMessagePoll(ctx, userID, peer, msgID)
		if !found || poll == nil {
			return tgEmptyUpdates(now)
		}
		update := tgUpdateMessagePoll(peer, msgID, poll)
		if update == nil {
			return tgEmptyUpdates(now)
		}
		users, chats := r.pollUpdateRefs(ctx, userID, peer, poll, domain.Channel{})
		return &tg.Updates{
			Updates: []tg.UpdateClass{update},
			Users:   users,
			Chats:   chats,
			Date:    now,
		}
	default:
		return tgEmptyUpdates(now)
	}
}

type privatePollSidesService interface {
	GetMessagePollSides(ctx context.Context, userID int64, peer domain.Peer, messageID, now int) (domain.PrivateMessagePollResult, error)
}

// channelUnreadPollVotesService and messageUnreadPollVotesService are optional
// production services that answer messages.getUnreadPollVotes directly from
// storage instead of the bounded history scan fallback.
type channelUnreadPollVotesService interface {
	ListUnreadPollVotes(ctx context.Context, userID int64, filter domain.UnreadPollVotesFilter) (domain.ChannelHistory, bool, error)
}

type messageUnreadPollVotesService interface {
	ListUnreadPollVotes(ctx context.Context, userID int64, filter domain.UnreadPollVotesFilter) (domain.MessageList, bool, error)
}

func nextOpenPollOption(existing [][]byte, text string) []byte {
	used := make(map[byte]struct{}, len(existing))
	for _, option := range existing {
		if len(option) == 1 {
			used[option[0]] = struct{}{}
		}
	}
	for i := 0; i <= 0xFF; i++ {
		if _, taken := used[byte(i)]; !taken {
			return []byte{byte(i)}
		}
	}
	// Fall back to a deterministic hash byte when every single-byte option is used.
	for i := 0; i <= 0xFF; i++ {
		candidate := byte(len(existing) + i)
		if _, taken := used[candidate]; !taken {
			return []byte{candidate}
		}
	}
	return nil
}

func (r *Router) onMessagesDeletePollAnswer(ctx context.Context, req *tg.MessagesDeletePollAnswerRequest) (tg.UpdatesClass, error) {
	if req.MsgID <= 0 || req.MsgID > domain.MaxMessageBoxID {
		return nil, messageIDInvalidErr()
	}
	if err := validatePollOption(req.Option); err != nil {
		return nil, err
	}
	userID, peer, err := r.reactionPeer(ctx, req.Peer, nil)
	if err != nil {
		return nil, err
	}
	channelView, err := r.requireActiveChannelPollMembership(ctx, userID, peer)
	if err != nil {
		return nil, err
	}
	poll, _, found := r.loadMessagePoll(ctx, userID, peer, req.MsgID)
	if !found || poll == nil {
		return nil, messageIDInvalidErr()
	}
	if !poll.OpenAnswers {
		return nil, tgerr400("POLL_OPEN_ANSWERS_NOT_ALLOWED")
	}
	service, ok := r.deps.Polls.(PollOpenAnswersService)
	if !ok || r.deps.Polls == nil {
		return nil, tgerr400("POLL_OPEN_ANSWERS_NOT_ALLOWED")
	}
	def, found, err := r.deps.Polls.GetPollDefinition(ctx, poll.ID)
	if err != nil {
		return nil, pollMutationErr(err)
	}
	if !found {
		return nil, messageIDInvalidErr()
	}
	if !r.canDeletePollAnswer(ctx, userID, peer, poll, def, req.Option, channelView) {
		return nil, tgerr.New(403, "MESSAGE_AUTHOR_REQUIRED")
	}
	now := int(r.clock.Now().Unix())
	if _, err := service.RemovePollOption(ctx, poll.ID, req.Option, now); err != nil {
		return nil, pollMutationErr(err)
	}
	return r.pollOpenAnswerUpdates(ctx, userID, peer, req.MsgID, now), nil
}

// requireActiveChannelPollMembership rejects channel poll mutations from
// public-channel preview viewers (left/kicked/banned/guest projections). It is a
// no-op for private peers and returns the caller's channel view for role checks.
func (r *Router) requireActiveChannelPollMembership(ctx context.Context, userID int64, peer domain.Peer) (domain.ChannelView, error) {
	if peer.Type != domain.PeerTypeChannel {
		return domain.ChannelView{}, nil
	}
	if r.deps.Channels == nil {
		return domain.ChannelView{}, channelInvalidErr(domain.ErrChannelInvalid)
	}
	view, err := r.deps.Channels.GetChannel(ctx, userID, peer.ID)
	if err != nil {
		return domain.ChannelView{}, channelInvalidErr(err)
	}
	if view.Channel.ID == 0 || view.Self.Status != domain.ChannelMemberActive || view.Self.Guest {
		return domain.ChannelView{}, channelInvalidErr(domain.ErrChannelPrivate)
	}
	return view, nil
}

// canDeletePollAnswer authorizes deleting an open poll answer: the poll creator,
// the user who added that answer, or a channel administrator holding the
// DeleteMessages moderation right.
func (r *Router) canDeletePollAnswer(ctx context.Context, userID int64, peer domain.Peer, poll *domain.MessagePoll, def domain.PollDefinition, option []byte, channelView domain.ChannelView) bool {
	if def.CreatorUserID == userID {
		return true
	}
	for _, answer := range def.Answers {
		if string(answer.Option) == string(option) && answer.AddedByUserID == userID {
			return true
		}
	}
	if poll != nil {
		for _, answer := range poll.Answers {
			if string(answer.Option) == string(option) && answer.AddedByUserID == userID {
				return true
			}
		}
	}
	if peer.Type != domain.PeerTypeChannel {
		return false
	}
	if channelView.Self.Role == domain.ChannelRoleCreator {
		return true
	}
	return channelView.Self.Role == domain.ChannelRoleAdmin && channelView.Self.AdminRights.DeleteMessages
}

func (r *Router) onMessagesGetUnreadPollVotes(ctx context.Context, req *tg.MessagesGetUnreadPollVotesRequest) (tg.MessagesMessagesClass, error) {
	if err := validateHistoryBounds(req.OffsetID, req.AddOffset, req.Limit, req.MaxID, req.MinID); err != nil {
		return nil, err
	}
	userID, peer, err := r.reactionPeer(ctx, req.Peer, nil)
	if err != nil {
		return nil, err
	}
	topMsgID, hasTopMsgID := req.GetTopMsgID()
	if hasTopMsgID && (topMsgID < 0 || topMsgID > domain.MaxMessageBoxID) {
		return nil, messageIDInvalidErr()
	}
	unread, hasUnread := r.deps.Polls.(PollUnreadVotesService)
	if !hasUnread || r.deps.Polls == nil {
		result := &tg.MessagesMessages{
			Messages: []tg.MessageClass{},
			Topics:   []tg.ForumTopicClass{},
			Chats:    r.chatsForInputPeer(ctx, userID, req.Peer),
			Users:    []tg.UserClass{},
		}
		r.applyPeerReadModelsToMessages(ctx, userID, result)
		return result, nil
	}
	readDate, err := unread.GetPollVotesReadDate(ctx, userID, peer, topMsgID)
	if err != nil {
		return nil, internalErr()
	}
	limit := req.Limit
	if limit <= 0 || limit > maxSearchResultsLimit {
		limit = 50
	}
	if limit > 100 {
		limit = 100
	}
	pollFilter := domain.UnreadPollVotesFilter{
		Peer:      peer,
		TopMsgID:  topMsgID,
		ReadDate:  readDate,
		OffsetID:  req.OffsetID,
		AddOffset: domain.ClampMessageHistoryAddOffset(req.AddOffset),
		Limit:     limit,
		MaxID:     req.MaxID,
		MinID:     req.MinID,
	}
	if peer.Type == domain.PeerTypeChannel && r.deps.Channels != nil {
		if provider, ok := r.deps.Channels.(channelUnreadPollVotesService); ok {
			history, supported, err := provider.ListUnreadPollVotes(ctx, userID, pollFilter)
			if err != nil {
				return nil, channelInvalidErr(err)
			}
			if supported {
				history = r.enrichChannelHistory(ctx, userID, history)
				return r.tgChannelHistoryMessages(ctx, userID, history), nil
			}
		}
	}
	if peer.Type == domain.PeerTypeUser && r.deps.Messages != nil {
		if provider, ok := r.deps.Messages.(messageUnreadPollVotesService); ok {
			list, supported, err := provider.ListUnreadPollVotes(ctx, userID, pollFilter)
			if err != nil {
				return nil, internalErr()
			}
			if supported {
				list = r.enrichMessageList(ctx, userID, list)
				return r.tgMessagesMessages(ctx, userID, list), nil
			}
		}
	}
	filterPollMessages := func(ids []int64) (map[int64]bool, error) {
		if len(ids) == 0 {
			return map[int64]bool{}, nil
		}
		polls := make([]int64, 0, len(ids))
		for _, pollID := range ids {
			def, found, err := r.deps.Polls.GetPollDefinition(ctx, pollID)
			if err != nil {
				return nil, err
			}
			if !found || def.CreatorUserID != userID {
				continue
			}
			polls = append(polls, pollID)
		}
		counts, err := unread.PollVoteCountAfter(ctx, polls, readDate)
		if err != nil {
			return nil, err
		}
		out := make(map[int64]bool, len(counts))
		for pollID, count := range counts {
			if count > 0 {
				out[pollID] = true
			}
		}
		return out, nil
	}
	const (
		unreadPollVotesScanPageSize = 100
		unreadPollVotesMaxScanPages = 20
	)
	switch peer.Type {
	case domain.PeerTypeChannel:
		if r.deps.Channels == nil {
			return &tg.MessagesMessages{Chats: r.chatsForInputPeer(ctx, userID, req.Peer)}, nil
		}
		offsetID := req.OffsetID
		addOffset := domain.ClampMessageHistoryAddOffset(req.AddOffset)
		var filtered domain.ChannelHistory
		seenMessageIDs := make(map[int]struct{}, limit)
		totalMatched := 0
		for page := 0; page < unreadPollVotesMaxScanPages; page++ {
			history, err := r.deps.Channels.GetHistory(ctx, userID, domain.ChannelHistoryFilter{
				ChannelID:                 peer.ID,
				TopMsgID:                  topMsgID,
				OffsetID:                  offsetID,
				AddOffset:                 addOffset,
				Limit:                     unreadPollVotesScanPageSize,
				MaxID:                     req.MaxID,
				MinID:                     req.MinID,
				IncludeHistoryClearAnchor: true,
			})
			if err != nil {
				return nil, channelInvalidErr(err)
			}
			if len(history.Messages) == 0 {
				break
			}
			if filtered.Channel.ID == 0 {
				filtered = history
				filtered.Messages = nil
				filtered.Count = 0
			}
			ids := make([]int64, 0, len(history.Messages))
			for _, msg := range history.Messages {
				if msg.Media != nil && msg.Media.Kind == domain.MessageMediaKindPoll && msg.Media.Poll != nil {
					ids = append(ids, msg.Media.Poll.ID)
				}
			}
			matched, err := filterPollMessages(ids)
			if err != nil {
				return nil, internalErr()
			}
			oldestID := 0
			for _, msg := range history.Messages {
				if msg.ID > 0 && (oldestID == 0 || msg.ID < oldestID) {
					oldestID = msg.ID
				}
				if msg.Media == nil || msg.Media.Kind != domain.MessageMediaKindPoll || msg.Media.Poll == nil || !matched[msg.Media.Poll.ID] {
					continue
				}
				if _, dup := seenMessageIDs[msg.ID]; dup {
					continue
				}
				seenMessageIDs[msg.ID] = struct{}{}
				totalMatched++
				if len(filtered.Messages) < limit {
					filtered.Messages = append(filtered.Messages, msg)
				}
			}
			if oldestID == 0 || (offsetID > 0 && oldestID >= offsetID) || len(history.Messages) < unreadPollVotesScanPageSize {
				break
			}
			offsetID = oldestID
			addOffset = 0
		}
		filtered = r.enrichChannelHistory(ctx, userID, filtered)
		filtered.Count = totalMatched
		return r.tgChannelHistoryMessages(ctx, userID, filtered), nil
	case domain.PeerTypeUser:
		if r.deps.Messages == nil {
			return &tg.MessagesMessages{Chats: r.chatsForInputPeer(ctx, userID, req.Peer)}, nil
		}
		offsetID := req.OffsetID
		addOffset := domain.ClampMessageHistoryAddOffset(req.AddOffset)
		var filtered domain.MessageList
		seenMessageIDs := make(map[int]struct{}, limit)
		totalMatched := 0
		for page := 0; page < unreadPollVotesMaxScanPages; page++ {
			list, err := r.deps.Messages.GetHistory(ctx, userID, domain.MessageFilter{
				HasPeer:   true,
				Peer:      peer,
				OffsetID:  offsetID,
				AddOffset: addOffset,
				Limit:     unreadPollVotesScanPageSize,
				MaxID:     req.MaxID,
				MinID:     req.MinID,
			})
			if err != nil {
				return nil, internalErr()
			}
			if len(list.Messages) == 0 {
				break
			}
			if filtered.Users == nil && len(list.Users) > 0 {
				filtered.Users = list.Users
			}
			ids := make([]int64, 0, len(list.Messages))
			for _, msg := range list.Messages {
				if msg.Media != nil && msg.Media.Kind == domain.MessageMediaKindPoll && msg.Media.Poll != nil {
					ids = append(ids, msg.Media.Poll.ID)
				}
			}
			matched, err := filterPollMessages(ids)
			if err != nil {
				return nil, internalErr()
			}
			oldestID := 0
			for _, msg := range list.Messages {
				if msg.ID > 0 && (oldestID == 0 || msg.ID < oldestID) {
					oldestID = msg.ID
				}
				if msg.Media == nil || msg.Media.Kind != domain.MessageMediaKindPoll || msg.Media.Poll == nil || !matched[msg.Media.Poll.ID] {
					continue
				}
				if _, dup := seenMessageIDs[msg.ID]; dup {
					continue
				}
				seenMessageIDs[msg.ID] = struct{}{}
				totalMatched++
				if len(filtered.Messages) < limit {
					filtered.Messages = append(filtered.Messages, msg)
				}
			}
			if oldestID == 0 || (offsetID > 0 && oldestID >= offsetID) || len(list.Messages) < unreadPollVotesScanPageSize {
				break
			}
			offsetID = oldestID
			addOffset = 0
		}
		filtered = r.enrichMessageList(ctx, userID, filtered)
		filtered.Count = totalMatched
		return r.tgMessagesMessages(ctx, userID, filtered), nil
	default:
		return nil, peerIDInvalidErr()
	}
}

func (r *Router) onMessagesReadPollVotes(ctx context.Context, req *tg.MessagesReadPollVotesRequest) (*tg.MessagesAffectedHistory, error) {
	authKeyID, _ := AuthKeyIDFrom(ctx)
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	peer, err := r.checkedDomainPeerFromInputPeer(ctx, userID, req.Peer)
	if err != nil {
		return nil, err
	}
	topMsgID, hasTopMsgID := req.GetTopMsgID()
	if hasTopMsgID && (topMsgID < 0 || topMsgID > domain.MaxMessageBoxID) {
		return nil, messageIDInvalidErr()
	}
	if unread, ok := r.deps.Polls.(PollUnreadVotesService); ok && r.deps.Polls != nil {
		if err := unread.SetPollVotesReadDate(ctx, userID, peer, topMsgID, int(r.clock.Now().Unix())); err != nil {
			return nil, internalErr()
		}
	}
	return r.affectedHistory(ctx, authKeyID, userID, 0)
}

func validatePollOptions(options [][]byte, allowEmpty bool) error {
	if len(options) == 0 {
		if allowEmpty {
			return nil
		}
		return optionInvalidErr()
	}
	if len(options) > maxPollVoteOptions {
		return optionsTooMuchErr()
	}
	for _, option := range options {
		if err := validatePollOption(option); err != nil {
			return err
		}
	}
	return nil
}

func validatePollOption(option []byte) error {
	if len(option) == 0 || len(option) > maxPollOptionBytes {
		return optionInvalidErr()
	}
	return nil
}

func validatePollAnswer(answer tg.PollAnswerClass) error {
	if answer == nil {
		return pollAnswerInvalidErr()
	}
	text := answer.GetText()
	if strings.TrimSpace(text.Text) == "" || utf8.RuneCountInString(text.Text) > domain.MaxPollAnswerTextLength {
		return pollAnswerInvalidErr()
	}
	if len(text.Entities) > maxMessageEntityCount {
		return limitInvalidErr()
	}
	switch typed := answer.(type) {
	case *tg.PollAnswer:
		if err := validatePollOption(typed.Option); err != nil {
			return err
		}
		if typed.Media != nil {
			return mediaInvalidErr()
		}
	case *tg.InputPollAnswer:
		if typed.Media != nil {
			return mediaInvalidErr()
		}
	default:
		return inputConstructorInvalidErr()
	}
	return nil
}
