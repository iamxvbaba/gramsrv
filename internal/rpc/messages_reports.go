package rpc

import (
	"context"
	"errors"
	"sort"
	"unicode/utf8"

	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tgerr"
	"go.uber.org/zap"

	compatandroid "telesrv/internal/compat/android"
	"telesrv/internal/domain"
)

type readMetricTelemetry struct {
	MessageID                     int   `json:"message_id"`
	ViewID                        int64 `json:"view_id"`
	TimeInViewMS                  int   `json:"time_in_view_ms"`
	ActiveTimeInViewMS            int   `json:"active_time_in_view_ms"`
	HeightToViewportRatioPermille int   `json:"height_to_viewport_ratio_permille"`
	SeenRangeRatioPermille        int   `json:"seen_range_ratio_permille"`
	// Layer 235 recommendation attribution. Optional: present only when the
	// client viewed the message through a feed recommendation.
	RecommendationID   int64  `json:"recommendation_id,omitempty"`
	RecommendationRank int    `json:"recommendation_rank,omitempty"`
	RecommendationRole string `json:"recommendation_role,omitempty"`
	Surface            string `json:"surface,omitempty"`
	EventTime          int    `json:"event_time,omitempty"`
}

func (r *Router) onMessagesReportSpam(ctx context.Context, peer tg.InputPeerClass) (bool, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return false, internalErr()
	}
	target, err := r.checkedDomainPeerFromInputPeer(ctx, userID, peer)
	if err != nil {
		return false, err
	}
	if r.deps.Moderation == nil {
		return false, internalErr()
	}
	if _, _, err := r.deps.Moderation.ReportPeer(
		ctx, userID, domain.ModerationSourceMessagesSpam, target,
		domain.ModerationReasonSpam, "spam", "", r.clock.Now(),
	); err != nil {
		return false, moderationReportError(err)
	}
	if err := r.setPeerSpam(ctx, userID, target, true); err != nil {
		return false, err
	}
	r.invalidateRPCProjectionForPeer(userID, target)
	return true, nil
}

// onMessagesReportNotSpam (Layer 235) clears the reporter's spam marking for a
// peer. It is the inverse of onMessagesReportSpam and does not touch the
// moderation report trail: an earlier report stays on file as evidence.
func (r *Router) onMessagesReportNotSpam(ctx context.Context, peer tg.InputPeerClass) (bool, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return false, internalErr()
	}
	target, err := r.checkedDomainPeerFromInputPeer(ctx, userID, peer)
	if err != nil {
		return false, err
	}
	if err := r.setPeerSpam(ctx, userID, target, false); err != nil {
		return false, err
	}
	r.invalidateRPCProjectionForPeer(userID, target)
	return true, nil
}

// setPeerSpam persists a viewer's peer spam marking. A nil store (the marking
// feature is unconfigured) is a no-op so reportSpam/reportNotSpam still succeed
// and only the per-viewer flag is unavailable.
func (r *Router) setPeerSpam(ctx context.Context, userID int64, peer domain.Peer, spam bool) error {
	if r.deps.PeerSpam == nil {
		return nil
	}
	if err := r.deps.PeerSpam.SetPeerSpam(ctx, userID, peer, spam); err != nil {
		r.log.Warn("persist peer spam marking failed", append(r.contextLogFields(ctx),
			zap.Int64("user_id", userID), zap.String("peer_type", string(peer.Type)),
			zap.Int64("peer_id", peer.ID), zap.Bool("spam", spam), zap.Error(err))...)
		return internalErr()
	}
	return nil
}

// withDialogSpamFlags overlays the viewing user's per-peer spam markings onto a
// loaded dialog list (dialog.spam, Layer 235). The list itself comes from the
// viewer-independent dialog store, so the flag is stamped at the response
// boundary; a store failure degrades to no flag rather than failing the read.
func (r *Router) withDialogSpamFlags(ctx context.Context, userID int64, list domain.DialogList) domain.DialogList {
	if r.deps.PeerSpam == nil || userID == 0 || len(list.Dialogs) == 0 {
		return list
	}
	peers := make([]domain.Peer, 0, len(list.Dialogs))
	for _, dialog := range list.Dialogs {
		if dialog.Peer.Type != "" && dialog.Peer.ID != 0 {
			peers = append(peers, dialog.Peer)
		}
	}
	if len(peers) == 0 {
		return list
	}
	marks, err := r.deps.PeerSpam.PeerSpamFor(ctx, userID, peers)
	if err != nil {
		r.log.Warn("load peer spam flags failed", append(r.contextLogFields(ctx),
			zap.Int64("user_id", userID), zap.Error(err))...)
		return list
	}
	hasSpam := false
	for _, peer := range peers {
		if marks[peer] {
			hasSpam = true
			break
		}
	}
	if !hasSpam {
		return list
	}
	// Copy the dialog slice before stamping: the caller may hold the list (the
	// dialogs store's snapshot cache, or a test fixture), and the flag must not
	// bleed across viewers.
	dialogs := make([]domain.Dialog, len(list.Dialogs))
	copy(dialogs, list.Dialogs)
	for i := range dialogs {
		if marks[dialogs[i].Peer] {
			dialogs[i].Spam = true
		}
	}
	list.Dialogs = dialogs
	return list
}

func (r *Router) onMessagesReport(ctx context.Context, req *tg.MessagesReportRequest) (tg.ReportResultClass, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	target, err := r.checkedDomainPeerFromInputPeer(ctx, userID, req.Peer)
	if err != nil {
		return nil, err
	}
	if len(req.ID) == 0 {
		if compatandroid.OfferInitialMessageReportOptions(
			string(ClientTypeFrom(ctx)),
			len(req.ID),
			req.Option,
			req.Message,
		) {
			return reportResultForOption("")
		}
		return nil, tgerr.New(400, "MESSAGE_ID_REQUIRED")
	}
	if len(req.ID) > maxGetMessagesIDs || len(req.Option) > maxReportOptionLength || utf8.RuneCountInString(req.Message) > maxReportCommentLength {
		return nil, limitInvalidErr()
	}
	for _, msgID := range req.ID {
		if msgID <= 0 || msgID > domain.MaxMessageBoxID {
			return nil, messageIDInvalidErr()
		}
	}
	result, err := reportResultForOption(string(req.Option))
	if err != nil {
		return nil, err
	}
	if _, final := result.(*tg.ReportResultReported); !final {
		return result, nil
	}
	reason, ok := moderationReasonForReportOption(string(req.Option))
	if !ok {
		return nil, tgerr.New(400, "OPTION_INVALID")
	}
	if r.deps.Moderation == nil {
		return nil, internalErr()
	}
	if _, _, err := r.deps.Moderation.ReportMessages(ctx, domain.ModerationMessageReportRequest{
		ReporterUserID: userID, Target: target, MessageIDs: req.ID,
		Reason: reason, Option: string(req.Option), Comment: req.Message,
		CreatedAt: r.clock.Now(),
	}); err != nil {
		return nil, moderationReportError(err)
	}
	return result, nil
}

func (r *Router) onMessagesReportReaction(ctx context.Context, req *tg.MessagesReportReactionRequest) (bool, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return false, internalErr()
	}
	if req.ID <= 0 || req.ID > domain.MaxMessageBoxID {
		return false, messageIDInvalidErr()
	}
	target, err := r.checkedDomainPeerFromInputPeer(ctx, userID, req.Peer)
	if err != nil {
		return false, err
	}
	reactor, err := r.checkedDomainPeerFromInputPeer(ctx, userID, req.ReactionPeer)
	if err != nil {
		return false, err
	}
	if reactor.Type != domain.PeerTypeUser || reactor.ID <= 0 {
		return false, peerIDInvalidErr()
	}
	if r.deps.Moderation == nil {
		return false, internalErr()
	}
	if _, _, err := r.deps.Moderation.ReportReaction(ctx, domain.ModerationReactionReportRequest{
		ReporterUserID: userID, Target: target, MessageID: req.ID,
		ReactorUserID: reactor.ID, CreatedAt: r.clock.Now(),
	}); err != nil {
		return false, moderationReportError(err)
	}
	return true, nil
}

func moderationReportError(err error) error {
	switch {
	case errors.Is(err, domain.ErrModerationEvidenceNotFound):
		return messageIDInvalidErr()
	case errors.Is(err, domain.ErrModerationPermissionDenied):
		return tgerr.New(403, "CHAT_ADMIN_REQUIRED")
	case errors.Is(err, domain.ErrModerationRateLimited):
		return floodWaitErr(60)
	case errors.Is(err, domain.ErrModerationReportInvalid):
		return inputRequestInvalidErr()
	default:
		return internalErr()
	}
}

func (r *Router) onMessagesReportMessagesDelivery(ctx context.Context, req *tg.MessagesReportMessagesDeliveryRequest) (bool, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return false, internalErr()
	}
	if len(req.ID) == 0 || len(req.ID) > maxGetMessagesIDs {
		return false, limitInvalidErr()
	}
	for _, msgID := range req.ID {
		if msgID <= 0 || msgID > domain.MaxMessageBoxID {
			return false, messageIDInvalidErr()
		}
	}
	peer, err := r.checkedDomainPeerFromInputPeer(ctx, userID, req.Peer)
	if err != nil {
		return false, err
	}
	if err := r.validateTelemetryMessageIDs(ctx, userID, peer, req.ID); err != nil {
		return false, err
	}
	ids := messageIDs64(req.ID)
	if r.deps.ClientTelemetry == nil {
		return false, internalErr()
	}
	if _, _, err := r.deps.ClientTelemetry.Record(
		ctx, userID, domain.ClientTelemetryMessageDelivery, peer, ids,
		struct {
			Push bool `json:"push"`
		}{Push: req.Push},
		r.clock.Now(),
	); err != nil {
		return false, clientTelemetryError(err)
	}
	return true, nil
}

func (r *Router) onMessagesReportReadMetrics(ctx context.Context, req *tg.MessagesReportReadMetricsRequest) (bool, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return false, internalErr()
	}
	if len(req.Metrics) == 0 || len(req.Metrics) > maxReadMetrics {
		return false, limitInvalidErr()
	}
	ids := make([]int, 0, len(req.Metrics))
	payload := make([]readMetricTelemetry, 0, len(req.Metrics))
	for _, metric := range req.Metrics {
		// A local (unsent) message id is stale telemetry, not an error.
		if metric.MsgID <= 0 || metric.MsgID > domain.MaxMessageBoxID {
			continue
		}
		if metric.ViewID == 0 || metric.TimeInViewMs < 0 ||
			metric.TimeInViewMs > 24*60*60*1000 ||
			metric.ActiveTimeInViewMs < 0 ||
			metric.ActiveTimeInViewMs > metric.TimeInViewMs ||
			metric.HeightToViewportRatioPermille < 0 ||
			metric.HeightToViewportRatioPermille > 1_000_000 ||
			metric.SeenRangeRatioPermille < 0 ||
			metric.SeenRangeRatioPermille > 1000 {
			return false, limitInvalidErr()
		}
		ids = append(ids, metric.MsgID)
		recommendationID, _ := metric.GetRecommendationID()
		recommendationRank, _ := metric.GetRecommendationRank()
		recommendationRole, _ := metric.GetRecommendationRole()
		surface, _ := metric.GetSurface()
		eventTime, _ := metric.GetEventTime()
		if recommendationID < 0 || recommendationRank < 0 || recommendationRank > maxReadMetricRank ||
			eventTime < 0 || eventTime > maxReadMetricEventTime ||
			utf8.RuneCountInString(recommendationRole) > maxReadMetricStringLen ||
			utf8.RuneCountInString(surface) > maxReadMetricStringLen {
			return false, limitInvalidErr()
		}
		payload = append(payload, readMetricTelemetry{
			MessageID: metric.MsgID, ViewID: metric.ViewID,
			TimeInViewMS:                  metric.TimeInViewMs,
			ActiveTimeInViewMS:            metric.ActiveTimeInViewMs,
			HeightToViewportRatioPermille: metric.HeightToViewportRatioPermille,
			SeenRangeRatioPermille:        metric.SeenRangeRatioPermille,
			RecommendationID:              recommendationID,
			RecommendationRank:            recommendationRank,
			RecommendationRole:            recommendationRole,
			Surface:                       surface,
			EventTime:                     eventTime,
		})
	}
	peer, err := r.checkedDomainPeerFromInputPeer(ctx, userID, req.Peer)
	if err != nil {
		return false, err
	}
	// The client reports views for messages it has already locally cached, so
	// some IDs can point at messages this server has since deleted or trimmed
	// out of history. Those are stale telemetry, not a protocol error: drop
	// them instead of answering MESSAGE_ID_INVALID, which makes the client
	// treat a routine stats flush as a failure.
	ids, payload, err = r.resolveTelemetryMessageIDs(ctx, userID, peer, ids, payload)
	if err != nil {
		return false, err
	}
	if len(ids) == 0 {
		return true, nil
	}
	sort.Slice(payload, func(i, j int) bool {
		return payload[i].MessageID < payload[j].MessageID
	})
	sort.Ints(ids)
	if r.deps.ClientTelemetry == nil {
		return false, internalErr()
	}
	distinct := make([]int, 0, len(ids))
	for i, id := range ids {
		if i == 0 || id != ids[i-1] {
			distinct = append(distinct, id)
		}
	}
	if _, _, err := r.deps.ClientTelemetry.Record(
		ctx, userID, domain.ClientTelemetryReadMetrics, peer,
		messageIDs64(distinct),
		struct {
			Metrics []readMetricTelemetry `json:"metrics"`
		}{Metrics: payload},
		r.clock.Now(),
	); err != nil {
		return false, clientTelemetryError(err)
	}
	return true, nil
}

func (r *Router) onMessagesReportMusicListen(ctx context.Context, req *tg.MessagesReportMusicListenRequest) (bool, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return false, internalErr()
	}
	if req.ListenedDuration < 0 || req.ListenedDuration > 24*60*60 {
		return false, limitInvalidErr()
	}
	document, err := r.musicDocumentFromInput(ctx, req.ID)
	if err != nil {
		return false, err
	}
	if r.deps.ClientTelemetry == nil {
		return false, internalErr()
	}
	if _, _, err := r.deps.ClientTelemetry.Record(
		ctx, userID, domain.ClientTelemetryMusicListen, domain.Peer{},
		[]int64{document.ID},
		struct {
			ListenedDuration int `json:"listened_duration"`
		}{ListenedDuration: req.ListenedDuration},
		r.clock.Now(),
	); err != nil {
		return false, clientTelemetryError(err)
	}
	return true, nil
}

func (r *Router) onMessagesReportSponsoredMessage(ctx context.Context, req *tg.MessagesReportSponsoredMessageRequest) (tg.ChannelsSponsoredMessageReportResultClass, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	if len(req.RandomID) == 0 || len(req.RandomID) > maxReportRandomIDLength || len(req.Option) > maxReportOptionLength {
		return nil, limitInvalidErr()
	}
	if r.deps.Moderation == nil {
		return nil, internalErr()
	}
	if _, err := r.deps.Moderation.SponsoredImpression(
		ctx, userID, req.RandomID, r.clock.Now(),
	); err != nil {
		if errors.Is(err, domain.ErrModerationImpressionExpired) ||
			errors.Is(err, domain.ErrModerationEvidenceNotFound) {
			return nil, tgerr.New(400, "RANDOM_ID_INVALID")
		}
		return nil, internalErr()
	}
	option := string(req.Option)
	if option == "" {
		return &tg.ChannelsSponsoredMessageReportResultChooseOption{
			Title: "Report sponsored message",
			Options: []tg.SponsoredMessageReportOption{
				{Text: "Scam or spam", Option: []byte("spam")},
				{Text: "Violence", Option: []byte("violence")},
				{Text: "Pornography", Option: []byte("pornography")},
				{Text: "Child abuse", Option: []byte("child_abuse")},
				{Text: "Illegal drugs", Option: []byte("illegal_drugs")},
				{Text: "Personal details", Option: []byte("personal_details")},
				{Text: "Fake or impersonation", Option: []byte("fake")},
				{Text: "Other", Option: []byte("other")},
			},
		}, nil
	}
	reason, ok := moderationReasonForReportOption(option)
	if option == "other" {
		reason, ok = domain.ModerationReasonOther, true
	}
	if !ok {
		return nil, tgerr.New(400, "OPTION_INVALID")
	}
	if _, _, err := r.deps.Moderation.ReportSponsored(
		ctx, userID, req.RandomID, reason, option, r.clock.Now(),
	); err != nil {
		if errors.Is(err, domain.ErrModerationImpressionExpired) ||
			errors.Is(err, domain.ErrModerationEvidenceNotFound) {
			return nil, tgerr.New(400, "RANDOM_ID_INVALID")
		}
		return nil, moderationReportError(err)
	}
	return &tg.ChannelsSponsoredMessageReportResultReported{}, nil
}

// validateTelemetryMessageIDs is the strict variant used by delivery reports:
// every ID must resolve to a message this server actually holds for the peer,
// otherwise the client claims work that never happened here.
func (r *Router) validateTelemetryMessageIDs(ctx context.Context, userID int64, peer domain.Peer, ids []int) error {
	existing, err := r.telemetryExistingMessageIDs(ctx, userID, peer, ids)
	if err != nil {
		return err
	}
	if len(existing) != len(ids) {
		return messageIDInvalidErr()
	}
	return nil
}

// resolveTelemetryMessageIDs is the lenient variant used by read metrics: IDs
// the server no longer holds (deleted/trimmed history) are dropped instead of
// turning a routine stats flush into an error.
func (r *Router) resolveTelemetryMessageIDs(ctx context.Context, userID int64, peer domain.Peer, ids []int, payload []readMetricTelemetry) ([]int, []readMetricTelemetry, error) {
	if len(ids) == 0 {
		return nil, []readMetricTelemetry{}, nil
	}
	// One message can be reported several times (one metric per view), so
	// the existence check runs on the distinct ids.
	unique := make([]int, 0, len(ids))
	seen := make(map[int]struct{}, len(ids))
	for _, id := range ids {
		if _, dup := seen[id]; !dup {
			seen[id] = struct{}{}
			unique = append(unique, id)
		}
	}
	existing, err := r.telemetryExistingMessageIDs(ctx, userID, peer, unique)
	if err != nil {
		return nil, nil, err
	}
	filteredIDs := make([]int, 0, len(ids))
	filteredPayload := make([]readMetricTelemetry, 0, len(payload))
	for i, id := range ids {
		if _, ok := existing[id]; !ok {
			continue
		}
		filteredIDs = append(filteredIDs, id)
		filteredPayload = append(filteredPayload, payload[i])
	}
	if len(filteredIDs) == 0 {
		return nil, []readMetricTelemetry{}, nil
	}
	return filteredIDs, filteredPayload, nil
}

func (r *Router) telemetryExistingMessageIDs(ctx context.Context, userID int64, peer domain.Peer, ids []int) (map[int]struct{}, error) {
	if len(ids) == 0 || len(ids) > domain.MaxGetMessageIDs {
		return nil, limitInvalidErr()
	}
	needed := make(map[int]struct{}, len(ids))
	for _, id := range ids {
		if id <= 0 || id > domain.MaxMessageBoxID {
			return nil, messageIDInvalidErr()
		}
		if _, duplicate := needed[id]; duplicate {
			return nil, messageIDInvalidErr()
		}
		needed[id] = struct{}{}
	}
	existing := make(map[int]struct{}, len(ids))
	switch peer.Type {
	case domain.PeerTypeUser:
		if r.deps.Messages == nil {
			return nil, internalErr()
		}
		list, err := r.deps.Messages.GetMessages(ctx, userID, ids)
		if err != nil {
			return nil, internalErr()
		}
		for _, message := range list.Messages {
			if message.Peer == peer {
				existing[message.ID] = struct{}{}
			}
		}
	case domain.PeerTypeChannel:
		if r.deps.Channels == nil {
			return nil, internalErr()
		}
		history, err := r.deps.Channels.GetMessages(ctx, userID, peer.ID, ids)
		if err != nil {
			return nil, internalErr()
		}
		for _, message := range history.Messages {
			existing[message.ID] = struct{}{}
		}
	default:
		return nil, peerIDInvalidErr()
	}
	return existing, nil
}

func messageIDs64(ids []int) []int64 {
	out := make([]int64, len(ids))
	for i, id := range ids {
		out[i] = int64(id)
	}
	return out
}

func clientTelemetryError(err error) error {
	switch {
	case errors.Is(err, domain.ErrClientTelemetryRateLimited):
		return floodWaitErr(60)
	case errors.Is(err, domain.ErrClientTelemetryInvalid):
		return inputRequestInvalidErr()
	default:
		return internalErr()
	}
}

func (r *Router) onMessagesGetSponsoredMessages(ctx context.Context, req *tg.MessagesGetSponsoredMessagesRequest) (tg.MessagesSponsoredMessagesClass, error) {
	if _, _, err := r.currentUserID(ctx); err != nil {
		return nil, internalErr()
	}
	return &tg.MessagesSponsoredMessagesEmpty{}, nil
}
