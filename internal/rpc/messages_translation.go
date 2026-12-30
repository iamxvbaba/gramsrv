package rpc

import (
	"context"
	"errors"

	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tgerr"
	"go.uber.org/zap"

	"telesrv/internal/domain"
)

const maxTranslationReferenceLength = 256

func validateTranslationReference(ref string, present bool) error {
	if present && len(ref) > maxTranslationReferenceLength {
		return inputRequestInvalidErr()
	}
	return nil
}

func (r *Router) onMessagesTranslateText(ctx context.Context, req *tg.MessagesTranslateTextRequest) (*tg.MessagesTranslateResult, error) {
	if req == nil {
		return nil, inputTextEmptyErr()
	}
	if ref, ok := req.GetRef(); ok {
		if err := validateTranslationReference(ref, true); err != nil {
			return nil, err
		}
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

	peerInput, idMode := req.GetPeer()
	ids, idsSet := req.GetID()
	texts, textMode := req.GetText()
	if idMode != idsSet || idMode == textMode {
		return nil, inputTextEmptyErr()
	}
	request := domain.TranslationRequest{
		UserID: userID,
		ToLang: req.ToLang,
		Tone:   req.Tone,
	}
	if idMode {
		peer, err := r.checkedTranslationPeer(ctx, userID, peerInput)
		if err != nil {
			return nil, r.translationPeerRPCError(ctx, userID, err)
		}
		request.Peer = peer
		request.IDs = append([]int(nil), ids...)
	} else {
		request.Texts = make([]domain.TranslationText, 0, len(texts))
		for _, text := range texts {
			request.Texts = append(request.Texts, domain.TranslationText{
				Text:     text.Text,
				Entities: domainMessageEntitiesForViewer(userID, text.Entities),
			})
		}
	}
	result, err := r.deps.Translation.Translate(ctx, request)
	if err != nil {
		return nil, translationRPCErr(err)
	}
	out := &tg.MessagesTranslateResult{Result: make([]tg.TextWithEntities, 0, len(result.Texts))}
	for _, text := range result.Texts {
		out.Result = append(out.Result, tg.TextWithEntities{
			Text:     text.Text,
			Entities: tgMessageEntities(text.Entities),
		})
	}
	return out, nil
}

func (r *Router) onMessagesTogglePeerTranslations(ctx context.Context, req *tg.MessagesTogglePeerTranslationsRequest) (bool, error) {
	if req == nil || req.Peer == nil {
		return false, peerIDInvalidErr()
	}
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return false, internalErr()
	}
	if r.deps.Translation == nil {
		return false, translationsDisabledErr()
	}
	if err := r.requireTranslationUser(ctx, userID); err != nil {
		return false, err
	}
	peer, err := r.checkedTranslationPeer(ctx, userID, req.Peer)
	if err != nil {
		return false, r.translationPeerRPCError(ctx, userID, err)
	}
	if _, err := r.deps.Translation.SetPeerDisabled(ctx, userID, peer, req.Disabled); err != nil {
		return false, translationRPCErr(err)
	}
	return true, nil
}

func (r *Router) requireTranslationUser(ctx context.Context, userID int64) error {
	if r.deps.Users == nil {
		return nil
	}
	self, err := r.deps.Users.Self(ctx, userID)
	if err != nil {
		return internalErr()
	}
	if self.Bot {
		return botMethodInvalidErr()
	}
	return nil
}

// errTranslationPeerInvalid marks a peer that cannot be resolved (unknown,
// forbidden or malformed), as opposed to an internal store failure. Callers map
// it to PEER_ID_INVALID; any other error is surfaced as INTERNAL and logged.
// CHANNEL_PRIVATE is folded in here deliberately: it matches the mapping
// translationRPCErr already applies to domain.ErrChannelPrivate for a peer
// resolved further down the translation path.
var errTranslationPeerInvalid = errors.New("translation peer invalid")

func (r *Router) checkedTranslationPeer(ctx context.Context, userID int64, input tg.InputPeerClass) (domain.Peer, error) {
	peer, err := r.checkedDomainPeerFromInputPeer(ctx, userID, input)
	if err != nil {
		// A peer that cannot be resolved must answer PEER_ID_INVALID, not INTERNAL.
		// The resolver returns tgerr codes (channelInvalidErr wraps the domain
		// errors), but a plain domain error is also accepted here defensively.
		if errors.Is(err, domain.ErrChannelPrivate) || errors.Is(err, domain.ErrChannelInvalid) ||
			tgerr.Is(err, "PEER_ID_INVALID") || tgerr.Is(err, "CHANNEL_INVALID") || tgerr.Is(err, "CHANNEL_PRIVATE") {
			return domain.Peer{}, errTranslationPeerInvalid
		}
		return domain.Peer{}, err
	}
	if peer.Type != domain.PeerTypeUser || r.deps.Users == nil {
		return peer, nil
	}
	var userInput tg.InputUserClass
	switch value := input.(type) {
	case *tg.InputPeerSelf:
		userInput = &tg.InputUserSelf{}
	case *tg.InputPeerUser:
		userInput = &tg.InputUser{UserID: value.UserID, AccessHash: value.AccessHash}
	default:
		return domain.Peer{}, errTranslationPeerInvalid
	}
	_, found, err := r.userFromInput(ctx, userID, userInput)
	if err != nil {
		// Wrap so an unwrapped caller still answers INTERNAL rather than leaking
		// the raw store error.
		return domain.Peer{}, internalErr()
	}
	if !found {
		return domain.Peer{}, errTranslationPeerInvalid
	}
	return peer, nil
}

// translationPeerRPCError maps a checkedTranslationPeer failure to PEER_ID_INVALID
// for unresolvable peers and INTERNAL (logged) for internal failures, so a
// transient store error is not reported to the client as a malformed peer.
func (r *Router) translationPeerRPCError(ctx context.Context, userID int64, err error) error {
	if errors.Is(err, errTranslationPeerInvalid) {
		return peerIDInvalidErr()
	}
	r.log.Warn("resolve translation peer failed", zap.Int64("user_id", userID), zap.Error(err))
	return internalErr()
}

func translationRPCErr(err error) error {
	switch {
	case errors.Is(err, domain.ErrTranslationInputEmpty):
		return inputTextEmptyErr()
	case errors.Is(err, domain.ErrTranslationInputTooLong):
		return inputTextTooLongErr()
	case errors.Is(err, domain.ErrTranslationLanguageInvalid):
		return toLangInvalidErr()
	case errors.Is(err, domain.ErrTranslationMessageInvalid), errors.Is(err, domain.ErrMessageIDInvalid):
		return msgIDInvalidErr()
	case errors.Is(err, domain.ErrTranslationPeerInvalid), errors.Is(err, domain.ErrChannelInvalid), errors.Is(err, domain.ErrChannelPrivate):
		return peerIDInvalidErr()
	case errors.Is(err, domain.ErrTranslationRateLimited):
		return translateReqQuotaExceededErr()
	case errors.Is(err, domain.ErrTranslationDisabled):
		return translationsDisabledErr()
	case errors.Is(err, domain.ErrTranslationTimeout):
		return translationTimeoutErr()
	case errors.Is(err, domain.ErrTranslationProviderUnavailable):
		return translateReqFailedErr()
	default:
		return internalErr()
	}
}
