package rpc

import (
	"context"
	"errors"
	"strings"

	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tgerr"

	"github.com/iamxvbaba/td/tlprofile"
	"telesrv/internal/domain"
)

func (r *Router) registerAiCompose(d *tlprofile.Dispatcher) {
	registerRPC[*tg.AicomposeGetTonesRequest](d, tlprofile.SemanticMethodAicomposeGetTones, func(ctx context.Context, layerRequest *tg.AicomposeGetTonesRequest) (any, error) {
		return r.onAicomposeGetTones(ctx, layerRequest.
			Hash)
	})
	registerRPC[*tg.AicomposeCreateToneRequest](d, tlprofile.SemanticMethodAicomposeCreateTone, func(ctx context.Context, layerRequest *tg.AicomposeCreateToneRequest) (any, error) {
		return r.onAicomposeCreateTone(ctx, layerRequest)
	})
	registerRPC[*tg.AicomposeUpdateToneRequest](d, tlprofile.SemanticMethodAicomposeUpdateTone, func(ctx context.Context, layerRequest *tg.AicomposeUpdateToneRequest) (any, error) {
		return r.onAicomposeUpdateTone(ctx, layerRequest)
	})
	registerRPC[*tg.AicomposeSaveToneRequest](d, tlprofile.SemanticMethodAicomposeSaveTone, func(ctx context.Context, layerRequest *tg.AicomposeSaveToneRequest) (any, error) {
		return r.onAicomposeSaveTone(ctx, layerRequest)
	})
	registerRPC[*tg.AicomposeDeleteToneRequest](d, tlprofile.SemanticMethodAicomposeDeleteTone, func(ctx context.Context, layerRequest *tg.AicomposeDeleteToneRequest) (any, error) {
		return r.onAicomposeDeleteTone(ctx, layerRequest.
			Tone)
	})
	registerRPC[*tg.AicomposeGetToneRequest](d, tlprofile.SemanticMethodAicomposeGetTone, func(ctx context.Context, layerRequest *tg.AicomposeGetToneRequest) (any, error) {
		return r.onAicomposeGetTone(ctx, layerRequest.
			Tone)
	})
	registerRPC[*tg.AicomposeGetToneExampleRequest](d, tlprofile.SemanticMethodAicomposeGetToneExample, func(ctx context.Context, layerRequest *tg.AicomposeGetToneExampleRequest) (any, error) {
		return r.onAicomposeGetToneExample(ctx, layerRequest)
	})
	// Layer 234 per-chat AI compose style, persisted with the cloud draft and
	// mirrored by draftMessage.ai_style / draftMessageEmpty.ai_style.
	registerRPC[*tg.AicomposeSetChatStyleRequest](d, tlprofile.SemanticMethodAicomposeSetChatStyle, func(ctx context.Context, layerRequest *tg.AicomposeSetChatStyleRequest) (any, error) {
		return r.onAicomposeSetChatStyle(ctx, layerRequest)
	})
}

func (r *Router) onAicomposeGetTones(ctx context.Context, hash int64) (tg.AicomposeTonesClass, error) {
	if r.deps.AICompose == nil {
		return &tg.AicomposeTones{Hash: 0, Tones: []tg.AiComposeToneClass{}, Users: []tg.UserClass{}}, nil
	}
	userID, err := r.currentAIComposeUserID(ctx)
	if err != nil {
		return nil, err
	}
	tones, notModified, err := r.deps.AICompose.ListTones(ctx, userID, hash)
	if err != nil {
		return nil, aiComposeErr(err)
	}
	if notModified {
		return &tg.AicomposeTonesNotModified{}, nil
	}
	return r.tgAIComposeTones(ctx, userID, tones), nil
}

func (r *Router) onAicomposeCreateTone(ctx context.Context, req *tg.AicomposeCreateToneRequest) (tg.AiComposeToneClass, error) {
	if r.deps.AICompose == nil {
		return nil, tgerr.New(400, "AICOMPOSE_TONE_INVALID")
	}
	userID, err := r.currentAIComposeUserID(ctx)
	if err != nil {
		return nil, err
	}
	tone, err := r.deps.AICompose.CreateTone(ctx, domain.AIComposeToneInput{
		UserID:        userID,
		DisplayAuthor: req.DisplayAuthor,
		EmojiID:       req.EmojiID,
		Title:         req.Title,
		Prompt:        req.Prompt,
	})
	if err != nil {
		return nil, aiComposeErr(err)
	}
	r.pushAIComposeTonesChanged(ctx, userID)
	return r.tgAIComposeTone(ctx, userID, tone), nil
}

func (r *Router) onAicomposeUpdateTone(ctx context.Context, req *tg.AicomposeUpdateToneRequest) (tg.AiComposeToneClass, error) {
	if r.deps.AICompose == nil {
		return nil, tgerr.New(400, "AICOMPOSE_TONE_INVALID")
	}
	userID, err := r.currentAIComposeUserID(ctx)
	if err != nil {
		return nil, err
	}
	ref, err := domainAIComposeToneRef(req.Tone)
	if err != nil {
		return nil, err
	}
	update := domain.AIComposeToneUpdate{
		Ref:    ref,
		UserID: userID,
	}
	if req.Flags.Has(0) {
		v := req.DisplayAuthor
		update.DisplayAuthor = &v
	}
	if req.Flags.Has(1) {
		v := req.EmojiID
		update.EmojiID = &v
	}
	if req.Flags.Has(2) {
		v := req.Title
		update.Title = &v
	}
	if req.Flags.Has(3) {
		v := req.Prompt
		update.Prompt = &v
	}
	tone, err := r.deps.AICompose.UpdateTone(ctx, update)
	if err != nil {
		return nil, aiComposeErr(err)
	}
	r.pushAIComposeTonesChanged(ctx, userID)
	return r.tgAIComposeTone(ctx, userID, tone), nil
}

func (r *Router) onAicomposeSaveTone(ctx context.Context, req *tg.AicomposeSaveToneRequest) (bool, error) {
	if r.deps.AICompose == nil {
		return false, tgerr.New(400, "AICOMPOSE_TONE_INVALID")
	}
	userID, err := r.currentAIComposeUserID(ctx)
	if err != nil {
		return false, err
	}
	ref, err := domainAIComposeToneRef(req.Tone)
	if err != nil {
		return false, err
	}
	if err := r.deps.AICompose.SaveTone(ctx, userID, ref, req.Unsave); err != nil {
		return false, aiComposeErr(err)
	}
	r.pushAIComposeTonesChanged(ctx, userID)
	return true, nil
}

func (r *Router) onAicomposeDeleteTone(ctx context.Context, tone tg.InputAiComposeToneClass) (bool, error) {
	if r.deps.AICompose == nil {
		return false, tgerr.New(400, "AICOMPOSE_TONE_INVALID")
	}
	userID, err := r.currentAIComposeUserID(ctx)
	if err != nil {
		return false, err
	}
	ref, err := domainAIComposeToneRef(tone)
	if err != nil {
		return false, err
	}
	if err := r.deps.AICompose.DeleteTone(ctx, userID, ref); err != nil {
		return false, aiComposeErr(err)
	}
	r.pushAIComposeTonesChanged(ctx, userID)
	return true, nil
}

func (r *Router) onAicomposeGetTone(ctx context.Context, tone tg.InputAiComposeToneClass) (tg.AicomposeTonesClass, error) {
	if r.deps.AICompose == nil {
		return &tg.AicomposeTones{Hash: 0, Tones: []tg.AiComposeToneClass{}, Users: []tg.UserClass{}}, nil
	}
	userID, err := r.currentAIComposeUserID(ctx)
	if err != nil {
		return nil, err
	}
	ref, err := domainAIComposeToneRef(tone)
	if err != nil {
		return nil, err
	}
	tones, err := r.deps.AICompose.GetTone(ctx, userID, ref)
	if err != nil {
		return nil, aiComposeErr(err)
	}
	return r.tgAIComposeTones(ctx, userID, tones), nil
}

func (r *Router) onAicomposeGetToneExample(ctx context.Context, req *tg.AicomposeGetToneExampleRequest) (*tg.AiComposeToneExample, error) {
	if r.deps.AICompose == nil {
		return nil, tgerr.New(400, "AICOMPOSE_TONE_INVALID")
	}
	userID, err := r.currentAIComposeUserID(ctx)
	if err != nil {
		return nil, err
	}
	ref, err := domainAIComposeToneRef(req.Tone)
	if err != nil {
		return nil, err
	}
	example, err := r.deps.AICompose.GetToneExample(ctx, userID, ref, req.Num)
	if err != nil {
		return nil, aiComposeErr(err)
	}
	return &tg.AiComposeToneExample{
		From: tgAIComposeText(example.From),
		To:   tgAIComposeText(example.To),
	}, nil
}

func (r *Router) onMessagesComposeMessageWithAI(ctx context.Context, req *tg.MessagesComposeMessageWithAIRequest) (*tg.MessagesComposedMessageWithAI, error) {
	if r.deps.AICompose == nil {
		return nil, tgerr.New(500, "AICOMPOSE_FAILED")
	}
	userID, err := r.currentAIComposeUserID(ctx)
	if err != nil {
		return nil, err
	}
	ref := domain.AIComposeToneRef{}
	if req.Flags.Has(2) || req.Tone != nil {
		ref, err = domainAIComposeOptionalToneRef(req.Tone)
		if err != nil {
			return nil, err
		}
	}
	in := domain.AIComposeRequest{
		UserID:          userID,
		Text:            domainAIComposeText(userID, req.Text),
		Proofread:       req.Proofread,
		Emojify:         req.Emojify,
		TranslateToLang: req.TranslateToLang,
		Tone:            ref,
	}
	result, err := r.deps.AICompose.Compose(ctx, in)
	if err != nil {
		return nil, aiComposeErr(err)
	}
	out := &tg.MessagesComposedMessageWithAI{
		ResultText: tgAIComposeText(result.ResultText),
	}
	if result.DiffText != nil {
		out.SetDiffText(tgAIComposeText(*result.DiffText))
	}
	return out, nil
}

// onAicomposeSetChatStyle persists the Layer 234 per-chat AI compose style. The
// style rides on the cloud draft (the client reads it back as
// draftMessage.ai_style / draftMessageEmpty.ai_style), so a peer with no draft
// text still keeps a style-only draft. Passing no style clears it.
func (r *Router) onAicomposeSetChatStyle(ctx context.Context, req *tg.AicomposeSetChatStyleRequest) (bool, error) {
	userID, err := r.currentAIComposeUserID(ctx)
	if err != nil {
		return false, err
	}
	if req == nil || req.Peer == nil {
		return false, peerIDInvalidErr()
	}
	peer, err := r.checkedDomainPeerFromInputPeer(ctx, userID, req.Peer)
	if err != nil {
		return false, err
	}
	style, err := domainAIComposeStyle(req)
	if err != nil {
		return false, err
	}
	if r.deps.Dialogs == nil {
		return true, nil
	}
	draft, found, err := r.deps.Dialogs.GetDraft(ctx, userID, peer, 0)
	if err != nil {
		return false, internalErr()
	}
	if !found {
		draft = domain.DialogDraft{}
	}
	draft.Peer = peer
	draft.TopMessageID = 0
	draft.AIStyle = style
	date := int(r.clock.Now().Unix())
	draft.Date = date
	changed, err := r.deps.Dialogs.SaveDraft(ctx, userID, draft)
	if err != nil {
		return false, dialogDraftErr(err)
	}
	if !changed {
		return true, nil
	}
	recorded := r.recordDraftMessageEvent(ctx, userID, peer, 0, &date)
	peerTL := tgPeer(peer)
	if peerTL == nil {
		return true, nil
	}
	update := &tg.UpdateDraftMessage{Peer: peerTL, Draft: tgDialogDraft(draft)}
	users, chats := r.peerObjectsForDraftUpdate(ctx, userID, peer)
	updates := &tg.Updates{
		Updates: appendAuxPtsBookkeeping([]tg.UpdateClass{update}, recorded),
		Users:   users,
		Chats:   chats,
		Date:    date,
		Seq:     0,
	}
	r.bookkeepAuxPtsForCurrentSession(ctx, recorded)
	r.pushUserUpdatesIfNoReliableDispatch(ctx, userID, updates)
	return true, nil
}

func (r *Router) currentAIComposeUserID(ctx context.Context) (int64, error) {
	userID, ok, err := r.currentUserID(ctx)
	if err != nil {
		return 0, internalErr()
	}
	if !ok {
		return 0, authKeyUnregisteredErr()
	}
	return userID, nil
}

func domainAIComposeToneRef(tone tg.InputAiComposeToneClass) (domain.AIComposeToneRef, error) {
	switch t := tone.(type) {
	case *tg.InputAiComposeToneDefault:
		return domain.AIComposeToneRef{Kind: domain.AIComposeToneRefDefault, DefaultTone: t.Tone}, nil
	case *tg.InputAiComposeToneID:
		return domain.AIComposeToneRef{Kind: domain.AIComposeToneRefID, ID: t.ID, AccessHash: t.AccessHash}, nil
	case *tg.InputAiComposeToneSlug:
		return domain.AIComposeToneRef{Kind: domain.AIComposeToneRefSlug, Slug: t.Slug}, nil
	default:
		return domain.AIComposeToneRef{}, inputConstructorInvalidErr()
	}
}

func domainAIComposeOptionalToneRef(tone tg.InputAiComposeToneClass) (domain.AIComposeToneRef, error) {
	switch t := tone.(type) {
	case *tg.InputAiComposeToneDefault:
		if strings.TrimSpace(t.Tone) == "" {
			return domain.AIComposeToneRef{}, nil
		}
	}
	return domainAIComposeToneRef(tone)
}

// domainAIComposeStyle converts the Layer 234 input style into a domain style;
// an absent or all-zero style clears the stored style (nil).
func domainAIComposeStyle(req *tg.AicomposeSetChatStyleRequest) (*domain.AIComposeStyle, error) {
	input, ok := req.GetStyle()
	if !ok {
		return nil, nil
	}
	out := domain.AIComposeStyle{Emojify: input.Emojify, Proofread: input.Proofread}
	if toLang, hasLang := input.GetToLang(); hasLang {
		out.ToLang = strings.TrimSpace(toLang)
	}
	if tone, hasTone := input.GetTone(); hasTone {
		ref, err := domainAIComposeToneRef(tone)
		if err != nil {
			return nil, err
		}
		out.Tone = ref
	}
	if out.Zero() {
		return nil, nil
	}
	return &out, nil
}

// tgDraftAIStyle builds the inputAiComposeStyle carried by a draft, or nil for an
// absent/zero style.
func tgDraftAIStyle(style *domain.AIComposeStyle) *tg.InputAiComposeStyle {
	if style == nil || style.Zero() {
		return nil
	}
	out := &tg.InputAiComposeStyle{Emojify: style.Emojify, Proofread: style.Proofread}
	if style.ToLang != "" {
		out.SetToLang(style.ToLang)
	}
	if tone := tgInputAIComposeTone(style.Tone); tone != nil {
		out.SetTone(tone)
	}
	return out
}

func tgInputAIComposeTone(ref domain.AIComposeToneRef) tg.InputAiComposeToneClass {
	switch ref.Kind {
	case domain.AIComposeToneRefDefault:
		return &tg.InputAiComposeToneDefault{Tone: ref.DefaultTone}
	case domain.AIComposeToneRefID:
		return &tg.InputAiComposeToneID{ID: ref.ID, AccessHash: ref.AccessHash}
	case domain.AIComposeToneRefSlug:
		return &tg.InputAiComposeToneSlug{Slug: ref.Slug}
	default:
		return nil
	}
}

func domainAIComposeText(viewerUserID int64, in tg.TextWithEntities) domain.AIComposeText {
	return domain.AIComposeText{
		Text:     in.Text,
		Entities: domainMessageEntitiesForViewer(viewerUserID, in.Entities),
	}
}

func tgAIComposeText(in domain.AIComposeText) tg.TextWithEntities {
	return tg.TextWithEntities{
		Text:     in.Text,
		Entities: tgMessageEntities(in.Entities),
	}
}

func (r *Router) tgAIComposeTones(ctx context.Context, userID int64, in domain.AIComposeTones) tg.AicomposeTonesClass {
	tones := make([]tg.AiComposeToneClass, 0, len(in.Tones))
	for _, tone := range in.Tones {
		tones = append(tones, r.tgAIComposeTone(ctx, userID, tone))
	}
	return &tg.AicomposeTones{
		Hash:  in.Hash,
		Tones: tones,
		Users: []tg.UserClass{},
	}
}

func (r *Router) tgAIComposeTone(_ context.Context, userID int64, in domain.AIComposeTone) tg.AiComposeToneClass {
	if in.Default {
		return &tg.AiComposeToneDefault{
			Tone:    in.Slug,
			EmojiID: in.EmojiID,
			Title:   in.Title,
		}
	}
	out := &tg.AiComposeTone{
		ID:         in.ID,
		AccessHash: in.AccessHash,
		Slug:       in.Slug,
		Title:      in.Title,
	}
	out.SetCreator(in.Creator || in.OwnerUserID == userID)
	if in.EmojiID != 0 {
		out.SetEmojiID(in.EmojiID)
	}
	if in.Prompt != "" {
		out.SetPrompt(in.Prompt)
	}
	if in.InstallsCount > 0 {
		out.SetInstallsCount(in.InstallsCount)
	}
	if in.AuthorID != 0 {
		out.SetAuthorID(in.AuthorID)
	}
	if in.ExampleEnglish != nil {
		out.SetExampleEnglish(tg.AiComposeToneExample{
			From: tgAIComposeText(in.ExampleEnglish.From),
			To:   tgAIComposeText(in.ExampleEnglish.To),
		})
	}
	return out
}

func (r *Router) pushAIComposeTonesChanged(ctx context.Context, userID int64) {
	r.pushUserMessageTransient(ctx, userID, "push ai compose tones update", &tg.UpdateShort{
		Update: &tg.UpdateAiComposeTones{},
		Date:   int(r.clock.Now().Unix()),
	})
}

func aiComposeErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, domain.ErrAIComposeToneNotFound):
		return tgerr.New(400, "TONE_NOT_FOUND")
	case errors.Is(err, domain.ErrAIComposeToneInvalid):
		return tgerr.New(400, "AICOMPOSE_TONE_INVALID")
	case errors.Is(err, domain.ErrAIComposeToneLimitExceeded):
		return tgerr.New(400, "TONES_SAVED_TOO_MANY")
	case errors.Is(err, domain.ErrAIComposeRateLimited):
		return floodWaitErr(60)
	case errors.Is(err, domain.ErrAIComposeInvalid):
		return inputRequestInvalidErr()
	case errors.Is(err, domain.ErrAIComposeDisabled):
		return tgerr.New(400, "AICOMPOSE_DISABLED")
	case errors.Is(err, domain.ErrAIComposeProviderTimeout):
		return tgerr.New(500, "AICOMPOSE_TIMEOUT")
	case errors.Is(err, domain.ErrAIComposeProviderUnavailable):
		return tgerr.New(500, "AICOMPOSE_FAILED")
	default:
		return internalErr()
	}
}
