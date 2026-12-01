package rpc

import (
	"context"
	"testing"

	"github.com/iamxvbaba/td/clock"
	"github.com/iamxvbaba/td/tg"
	"go.uber.org/zap/zaptest"

	aiapp "telesrv/internal/app/ai"
	appdialogs "telesrv/internal/app/dialogs"
	"telesrv/internal/domain"
	"telesrv/internal/store/memory"
)

func newAIComposeStyleRouter(t *testing.T) *Router {
	t.Helper()
	return New(Config{}, Deps{
		AICompose: aiapp.NewService(memory.NewAIComposeStore()),
		Dialogs:   appdialogs.NewService(memory.NewDialogStore(), memory.NewChannelStore()),
	}, zaptest.NewLogger(t), clock.System)
}

func selfDraft(t *testing.T, r *Router, userID int64) (domain.DialogDraft, bool) {
	t.Helper()
	draft, found, err := r.deps.Dialogs.GetDraft(context.Background(), userID, domain.Peer{Type: domain.PeerTypeUser, ID: userID}, 0)
	if err != nil {
		t.Fatalf("GetDraft: %v", err)
	}
	return draft, found
}

// Layer 234 aicompose.setChatStyle stores the per-chat style on the cloud draft
// (a style-only peer keeps a draftMessageEmpty carrying ai_style), a draft save
// preserves it, and passing no style clears it.
func TestLayer234AicomposeSetChatStylePersistsOnDraft(t *testing.T) {
	r := newAIComposeStyleRouter(t)
	ctx := WithUserID(context.Background(), 1001)

	style := &tg.InputAiComposeStyle{Emojify: true}
	style.SetToLang("en")
	style.SetTone(&tg.InputAiComposeToneDefault{Tone: "formal"})
	setReq := &tg.AicomposeSetChatStyleRequest{Peer: &tg.InputPeerSelf{}}
	setReq.SetStyle(*style)
	if ok, err := r.onAicomposeSetChatStyle(ctx, setReq); err != nil || !ok {
		t.Fatalf("setChatStyle = %v, %v; want true", ok, err)
	}

	draft, found := selfDraft(t, r, 1001)
	if !found {
		t.Fatal("style-only draft was not stored")
	}
	if draft.AIStyle == nil || !draft.AIStyle.Emojify || draft.AIStyle.ToLang != "en" || draft.AIStyle.Tone.DefaultTone != "formal" {
		t.Fatalf("stored style = %+v", draft.AIStyle)
	}
	empty, ok := tgDialogDraft(draft).(*tg.DraftMessageEmpty)
	if !ok {
		t.Fatalf("style-only draft class = %T, want *tg.DraftMessageEmpty", tgDialogDraft(draft))
	}
	projected, ok := empty.GetAiStyle()
	if !ok || !projected.Emojify {
		t.Fatalf("draftMessageEmpty.ai_style = %+v, %v", projected, ok)
	}
	if lang, ok := projected.GetToLang(); !ok || lang != "en" {
		t.Fatalf("ai_style.to_lang = %q, %v", lang, ok)
	}
	if tone := projected.Tone; tone == nil {
		t.Fatal("ai_style.tone = nil, want the default tone")
	}

	// messages.saveDraft has no ai_style field, so it must carry the stored
	// style forward rather than clearing it.
	if ok, err := r.onMessagesSaveDraft(ctx, &tg.MessagesSaveDraftRequest{Peer: &tg.InputPeerSelf{}, Message: "hello"}); err != nil || !ok {
		t.Fatalf("saveDraft = %v, %v; want true", ok, err)
	}
	saved, found := selfDraft(t, r, 1001)
	if !found || saved.Message != "hello" || saved.AIStyle == nil || !saved.AIStyle.Emojify {
		t.Fatalf("draft after save = %+v (found=%v), want content plus the preserved style", saved, found)
	}

	// Clearing the style (no style flag) drops it while keeping the text.
	if ok, err := r.onAicomposeSetChatStyle(ctx, &tg.AicomposeSetChatStyleRequest{Peer: &tg.InputPeerSelf{}}); err != nil || !ok {
		t.Fatalf("clearChatStyle = %v, %v; want true", ok, err)
	}
	cleared, found := selfDraft(t, r, 1001)
	if !found || cleared.Message != "hello" || cleared.AIStyle != nil {
		t.Fatalf("draft after clear = %+v (found=%v), want text without style", cleared, found)
	}
	message, ok := tgDialogDraft(cleared).(*tg.DraftMessage)
	if !ok {
		t.Fatalf("content draft class = %T, want *tg.DraftMessage", tgDialogDraft(cleared))
	}
	if _, hasStyle := message.GetAiStyle(); hasStyle {
		t.Fatal("cleared draft still carries ai_style")
	}
}
