package rpc

import (
	"context"
	"strings"
	"testing"

	"github.com/iamxvbaba/td/clock"
	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tgerr"
	"go.uber.org/zap/zaptest"

	aiapp "telesrv/internal/app/ai"
	"telesrv/internal/domain"
	"telesrv/internal/store/memory"
)

type richAITestProvider struct {
	seen []aiapp.ProviderRequest
	text string
	err  error
}

func (p *richAITestProvider) Name() string { return "rich-ai-test" }

func (p *richAITestProvider) Compose(_ context.Context, req aiapp.ProviderRequest) (domain.AIComposeText, error) {
	p.seen = append(p.seen, req)
	if p.err != nil {
		return domain.AIComposeText{}, p.err
	}
	return domain.AIComposeText{Text: p.text}, nil
}

func newRichAITestService(provider aiapp.Provider) *aiapp.Service {
	return aiapp.NewService(memory.NewAIComposeStore(), aiapp.WithProvider(provider))
}

func TestRichBlocksPlainTextHandlesStructuredBlocks(t *testing.T) {
	caption := tg.PageCaption{
		Text:   &tg.TextPlain{Text: "caption"},
		Credit: &tg.TextPlain{Text: "credit"},
	}
	blocks := []tg.PageBlockClass{
		&tg.PageBlockHeading2{Text: &tg.TextPlain{Text: "Heading"}},
		&tg.PageBlockParagraph{Text: &tg.TextConcat{Texts: []tg.RichTextClass{
			&tg.TextPlain{Text: "Hello "},
			&tg.TextBold{Text: &tg.TextPlain{Text: "bold"}},
			&tg.TextCustomEmoji{DocumentID: 1, Alt: ":rocket:"},
		}}},
		&tg.PageBlockList{Items: []tg.PageListItemClass{
			&tg.PageListItemText{Checkbox: true, Checked: true, Text: &tg.TextPlain{Text: "done"}},
			&tg.PageListItemBlocks{Blocks: []tg.PageBlockClass{
				&tg.PageBlockParagraph{Text: &tg.TextPlain{Text: "nested item"}},
			}},
		}},
		&tg.PageBlockOrderedList{Items: []tg.PageListOrderedItemClass{
			&tg.PageListOrderedItemText{Text: &tg.TextPlain{Text: "first"}},
			&tg.PageListOrderedItemBlocks{Blocks: []tg.PageBlockClass{
				&tg.PageBlockParagraph{Text: &tg.TextPlain{Text: "second"}},
			}},
		}},
		&tg.PageBlockTable{
			Title: &tg.TextPlain{Text: "Totals"},
			Rows: []tg.PageTableRow{
				{Cells: []tg.PageTableCell{
					{Header: true, Text: &tg.TextPlain{Text: "Q1"}},
					{Header: true, Text: &tg.TextPlain{Text: "10"}},
				}},
			},
		},
		&tg.PageBlockDetails{Title: &tg.TextPlain{Text: "More"}, Blocks: []tg.PageBlockClass{
			&tg.PageBlockParagraph{Text: &tg.TextPlain{Text: "inside"}},
		}},
		&tg.PageBlockBlockquote{Text: &tg.TextPlain{Text: "quote"}, Caption: &tg.TextPlain{Text: "who"}},
		&tg.PageBlockPhoto{PhotoID: 1, Caption: caption},
	}
	got := richBlocksPlainText(blocks)
	for _, want := range []string{
		"Heading",
		"Hello bold:rocket:",
		"[x] - done",
		"nested item",
		"1. first",
		"2. second",
		"Totals",
		"Q1 | 10",
		"More",
		"inside",
		"quote",
		"who",
		"caption",
		"credit",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("plain rich text = %q, missing %q", got, want)
		}
	}
}

func TestMessagesComposeRichMessageWithAI(t *testing.T) {
	provider := &richAITestProvider{text: "Polished rich message."}
	r := New(Config{}, Deps{AICompose: newRichAITestService(provider)}, zaptest.NewLogger(t), clock.System)
	ctx := WithUserID(context.Background(), 1001)

	req := &tg.MessagesComposeRichMessageWithAIRequest{Proofread: true}
	req.SetText(&tg.InputRichMessage{Rtl: true, Blocks: []tg.PageBlockClass{
		&tg.PageBlockTitle{Text: &tg.TextPlain{Text: "Title"}},
		&tg.PageBlockParagraph{Text: &tg.TextConcat{Texts: []tg.RichTextClass{
			&tg.TextPlain{Text: "Hello "},
			&tg.TextItalic{Text: &tg.TextPlain{Text: "rich"}},
		}}},
	}})
	got, err := r.onMessagesComposeRichMessageWithAI(ctx, req)
	if err != nil {
		t.Fatalf("composeRichMessageWithAI: %v", err)
	}
	if !got.Result.Rtl || len(got.Result.Blocks) != 1 {
		t.Fatalf("composed result = %+v, want rtl paragraph", got.Result)
	}
	paragraph, ok := got.Result.Blocks[0].(*tg.PageBlockParagraph)
	if !ok {
		t.Fatalf("composed block = %T, want *tg.PageBlockParagraph", got.Result.Blocks[0])
	}
	if text, ok := paragraph.Text.(*tg.TextPlain); !ok || text.Text != "Polished rich message." {
		t.Fatalf("composed paragraph = %+v", paragraph.Text)
	}
	if len(provider.seen) != 1 {
		t.Fatalf("provider calls = %d, want 1", len(provider.seen))
	}
	seen := provider.seen[0]
	if seen.Request.Text.Text != "Title\nHello rich" {
		t.Fatalf("provider input = %q, want flattened rich text", seen.Request.Text.Text)
	}
	if seen.Purpose != aiapp.ProviderPurposeCompose || !seen.Request.Proofread || !strings.Contains(seen.Instruction, "Fix spelling") {
		t.Fatalf("provider request = %+v, want compose proofread", seen)
	}
}

func TestMessagesComposeRichMessageWithAIParsesMarkdown(t *testing.T) {
	provider := &richAITestProvider{text: "Rewritten."}
	r := New(Config{}, Deps{AICompose: newRichAITestService(provider)}, zaptest.NewLogger(t), clock.System)
	ctx := WithUserID(context.Background(), 1001)

	req := &tg.MessagesComposeRichMessageWithAIRequest{}
	req.SetEmojify(true)
	req.SetText(&tg.InputRichMessageMarkdown{Rtl: true, Markdown: "Hello **rich** world"})
	got, err := r.onMessagesComposeRichMessageWithAI(ctx, req)
	if err != nil {
		t.Fatalf("compose markdown rich message: %v", err)
	}
	if !got.Result.Rtl {
		t.Fatal("composed markdown result lost rtl")
	}
	if len(provider.seen) != 1 || provider.seen[0].Request.Text.Text != "Hello rich world" {
		t.Fatalf("provider input = %+v, want markdown flattened", provider.seen)
	}
}

func TestMessagesComposeRichMessageWithAIErrors(t *testing.T) {
	ctx := WithUserID(context.Background(), 1001)
	r := New(Config{}, Deps{AICompose: newRichAITestService(&richAITestProvider{text: "ok"})}, zaptest.NewLogger(t), clock.System)
	if _, err := r.onMessagesComposeRichMessageWithAI(ctx, &tg.MessagesComposeRichMessageWithAIRequest{}); !tgerr.Is(err, "INPUT_TEXT_EMPTY") {
		t.Fatalf("missing text err = %v, want INPUT_TEXT_EMPTY", err)
	}
	req := &tg.MessagesComposeRichMessageWithAIRequest{}
	req.SetText(&tg.InputRichMessage{})
	if _, err := r.onMessagesComposeRichMessageWithAI(ctx, req); !tgerr.Is(err, "INPUT_TEXT_EMPTY") {
		t.Fatalf("empty blocks err = %v, want INPUT_TEXT_EMPTY", err)
	}
	req = &tg.MessagesComposeRichMessageWithAIRequest{}
	req.SetText(&tg.InputRichMessage{Blocks: []tg.PageBlockClass{
		&tg.PageBlockPhoto{PhotoID: 1, Caption: richEmptyCaption()},
	}})
	if _, err := r.onMessagesComposeRichMessageWithAI(ctx, req); !tgerr.Is(err, "INPUT_TEXT_EMPTY") {
		t.Fatalf("media-only rich err = %v, want INPUT_TEXT_EMPTY", err)
	}
	noService := New(Config{}, Deps{}, zaptest.NewLogger(t), clock.System)
	req = &tg.MessagesComposeRichMessageWithAIRequest{}
	req.SetText(&tg.InputRichMessage{Blocks: richTextBlocks()})
	if _, err := noService.onMessagesComposeRichMessageWithAI(ctx, req); !tgerr.Is(err, "AICOMPOSE_FAILED") {
		t.Fatalf("nil service err = %v, want AICOMPOSE_FAILED", err)
	}
	req.SetProofread(true)
	timeout := New(Config{}, Deps{AICompose: newRichAITestService(&richAITestProvider{err: domain.ErrAIComposeProviderTimeout})}, zaptest.NewLogger(t), clock.System)
	if _, err := timeout.onMessagesComposeRichMessageWithAI(ctx, req); !tgerr.Is(err, "AICOMPOSE_TIMEOUT") {
		t.Fatalf("provider timeout err = %v, want AICOMPOSE_TIMEOUT", err)
	}
}

func TestMessagesSummarizeTextPrivateRichAndPlainMessages(t *testing.T) {
	ctx := context.Background()
	r, owner, friend := newMediaTestRouter(t)
	provider := &richAITestProvider{text: "Short summary."}
	r.deps.AICompose = newRichAITestService(provider)
	ownerCtx := WithUserID(ctx, owner.ID)
	peer := &tg.InputPeerUser{UserID: friend.ID, AccessHash: friend.AccessHash}

	updates, err := r.onMessagesSendMessage(ownerCtx, &tg.MessagesSendMessageRequest{
		Peer:        peer,
		RandomID:    7301,
		RichMessage: &tg.InputRichMessage{Rtl: true, Blocks: richTextBlocksWith("Report", "Quarterly revenue grew.")},
	})
	if err != nil {
		t.Fatalf("send rich message: %v", err)
	}
	richMsg := newMessageFromUpdates(t, updates)
	req := &tg.MessagesSummarizeTextRequest{Peer: peer, ID: richMsg.ID}
	req.SetToLang("de")
	req.SetTone("concise")
	got, err := r.onMessagesSummarizeText(ownerCtx, req)
	if err != nil {
		t.Fatalf("summarize rich message: %v", err)
	}
	if got.Text != "Short summary." {
		t.Fatalf("summary = %q, want provider text", got.Text)
	}
	if len(provider.seen) != 1 {
		t.Fatalf("provider calls = %d, want 1", len(provider.seen))
	}
	seen := provider.seen[0]
	if seen.Request.Text.Text != "Report\nQuarterly revenue grew." {
		t.Fatalf("summarize input = %q", seen.Request.Text.Text)
	}
	if seen.Purpose != aiapp.ProviderPurposeTextGeneration {
		t.Fatalf("summarize purpose = %q", seen.Purpose)
	}
	for _, want := range []string{"Summarize", "language code de", "concise"} {
		if !strings.Contains(seen.Instruction, want) {
			t.Fatalf("summarize instruction = %q, missing %q", seen.Instruction, want)
		}
	}

	updates, err = r.onMessagesSendMessage(ownerCtx, &tg.MessagesSendMessageRequest{
		Peer:     peer,
		RandomID: 7302,
		Message:  "Plain body text.",
	})
	if err != nil {
		t.Fatalf("send plain message: %v", err)
	}
	plainMsg := newMessageFromUpdates(t, updates)
	if _, err := r.onMessagesSummarizeText(ownerCtx, &tg.MessagesSummarizeTextRequest{Peer: peer, ID: plainMsg.ID}); err != nil {
		t.Fatalf("summarize plain message: %v", err)
	}
	if len(provider.seen) != 2 || provider.seen[1].Request.Text.Text != "Plain body text." {
		t.Fatalf("plain summarize input = %+v", provider.seen)
	}

	if _, err := r.onMessagesSummarizeText(ownerCtx, &tg.MessagesSummarizeTextRequest{Peer: peer, ID: richMsg.ID + 1000}); !tgerr.Is(err, "MSG_ID_INVALID") {
		t.Fatalf("missing message err = %v, want MSG_ID_INVALID", err)
	}
}

func TestMessagesSummarizeTextChannel(t *testing.T) {
	ctx := context.Background()
	r, owner, channel := newRichChannelTestRouter(t)
	provider := &richAITestProvider{text: "Channel summary."}
	r.deps.AICompose = newRichAITestService(provider)
	ownerCtx := WithUserID(ctx, owner.ID)
	peer := &tg.InputPeerChannel{ChannelID: channel.ID, AccessHash: channel.AccessHash}

	updates, err := r.onMessagesSendMessage(ownerCtx, &tg.MessagesSendMessageRequest{
		Peer:        peer,
		RandomID:    7311,
		RichMessage: &tg.InputRichMessage{Blocks: richTextBlocksWith("Launch", "Details are ready.")},
	})
	if err != nil {
		t.Fatalf("send channel rich message: %v", err)
	}
	msg := newMessageFromUpdates(t, updates)
	got, err := r.onMessagesSummarizeText(ownerCtx, &tg.MessagesSummarizeTextRequest{Peer: peer, ID: msg.ID})
	if err != nil {
		t.Fatalf("summarize channel message: %v", err)
	}
	if got.Text != "Channel summary." || len(provider.seen) != 1 || provider.seen[0].Request.Text.Text != "Launch\nDetails are ready." {
		t.Fatalf("channel summary = %q, provider = %+v", got.Text, provider.seen)
	}
}

func TestMessagesTranslateRichMessageTextMode(t *testing.T) {
	svc := &captureTranslationService{}
	r := New(Config{}, Deps{Translation: svc}, zaptest.NewLogger(t), clock.System)
	ctx := WithUserID(context.Background(), 1001)

	req := &tg.MessagesTranslateRichMessageRequest{ToLang: "fr"}
	req.SetText([]tg.InputRichMessageClass{
		&tg.InputRichMessage{Rtl: true, Blocks: richTextBlocksWith("Bonjour", "Le monde")},
		&tg.InputRichMessageMarkdown{Markdown: "Hello **bold**"},
	})
	got, err := r.onMessagesTranslateRichMessage(ctx, req)
	if err != nil {
		t.Fatalf("translateRichMessage text mode: %v", err)
	}
	if len(got.Result) != 2 {
		t.Fatalf("translated results = %d, want 2", len(got.Result))
	}
	if !got.Result[0].Rtl || got.Result[1].Rtl {
		t.Fatalf("rtl flags = %v/%v, want true/false", got.Result[0].Rtl, got.Result[1].Rtl)
	}
	for i, wantText := range []string{"translated:Bonjour\nLe monde", "translated:Hello bold"} {
		if len(got.Result[i].Blocks) != 1 {
			t.Fatalf("result[%d] blocks = %d", i, len(got.Result[i].Blocks))
		}
		para, ok := got.Result[i].Blocks[0].(*tg.PageBlockParagraph)
		if !ok {
			t.Fatalf("result[%d] block = %T", i, got.Result[i].Blocks[0])
		}
		if text, ok := para.Text.(*tg.TextPlain); !ok || text.Text != wantText {
			t.Fatalf("result[%d] text = %+v, want %q", i, para.Text, wantText)
		}
	}
	if len(svc.request.Texts) != 2 || svc.request.Texts[0].Text != "Bonjour\nLe monde" || svc.request.Texts[1].Text != "Hello bold" {
		t.Fatalf("translation request texts = %+v", svc.request.Texts)
	}
	if svc.request.ToLang != "fr" || svc.request.UserID != 1001 {
		t.Fatalf("translation request = %+v", svc.request)
	}
}

func TestMessagesTranslateRichMessageByIDPrivateAndChannel(t *testing.T) {
	ctx := context.Background()
	r, owner, friend := newMediaTestRouter(t)
	svc := &captureTranslationService{}
	r.deps.Translation = svc
	ownerCtx := WithUserID(ctx, owner.ID)
	peer := &tg.InputPeerUser{UserID: friend.ID, AccessHash: friend.AccessHash}

	updates, err := r.onMessagesSendMessage(ownerCtx, &tg.MessagesSendMessageRequest{
		Peer:        peer,
		RandomID:    7321,
		RichMessage: &tg.InputRichMessage{Rtl: true, Blocks: richTextBlocksWith("Rich Title", "First paragraph.")},
	})
	if err != nil {
		t.Fatalf("send rich message: %v", err)
	}
	richMsg := newMessageFromUpdates(t, updates)
	updates, err = r.onMessagesSendMessage(ownerCtx, &tg.MessagesSendMessageRequest{
		Peer:     peer,
		RandomID: 7322,
		Message:  "Plain body.",
	})
	if err != nil {
		t.Fatalf("send plain message: %v", err)
	}
	plainMsg := newMessageFromUpdates(t, updates)

	req := &tg.MessagesTranslateRichMessageRequest{ToLang: "es"}
	req.SetPeer(peer)
	req.SetID([]int{richMsg.ID, plainMsg.ID})
	got, err := r.onMessagesTranslateRichMessage(ownerCtx, req)
	if err != nil {
		t.Fatalf("translateRichMessage id mode: %v", err)
	}
	if len(got.Result) != 2 || !got.Result[0].Rtl || got.Result[1].Rtl {
		t.Fatalf("id mode results = %+v", got.Result)
	}
	if len(svc.request.Texts) != 2 || svc.request.Texts[0].Text != "Rich Title\nFirst paragraph." || svc.request.Texts[1].Text != "Plain body." {
		t.Fatalf("id translation texts = %+v", svc.request.Texts)
	}

	channelRouter, channelOwner, channel := newRichChannelTestRouter(t)
	channelSvc := &captureTranslationService{}
	channelRouter.deps.Translation = channelSvc
	channelPeer := &tg.InputPeerChannel{ChannelID: channel.ID, AccessHash: channel.AccessHash}
	channelUpdates, err := channelRouter.onMessagesSendMessage(WithUserID(ctx, channelOwner.ID), &tg.MessagesSendMessageRequest{
		Peer:        channelPeer,
		RandomID:    7331,
		RichMessage: &tg.InputRichMessage{Rtl: true, Blocks: richTextBlocksWith("Channel", "Post body")},
	})
	if err != nil {
		t.Fatalf("send channel rich message: %v", err)
	}
	channelMsg := newMessageFromUpdates(t, channelUpdates)
	channelReq := &tg.MessagesTranslateRichMessageRequest{ToLang: "es"}
	channelReq.SetPeer(channelPeer)
	channelReq.SetID([]int{channelMsg.ID})
	channelGot, err := channelRouter.onMessagesTranslateRichMessage(WithUserID(ctx, channelOwner.ID), channelReq)
	if err != nil {
		t.Fatalf("translate channel rich message: %v", err)
	}
	if len(channelGot.Result) != 1 || !channelGot.Result[0].Rtl || len(channelSvc.request.Texts) != 1 || channelSvc.request.Texts[0].Text != "Channel\nPost body" {
		t.Fatalf("channel translation = %+v / %+v", channelGot.Result, channelSvc.request.Texts)
	}
}

func TestMessagesTranslateRichMessageErrors(t *testing.T) {
	ctx := WithUserID(context.Background(), 1001)
	noService := New(Config{}, Deps{}, zaptest.NewLogger(t), clock.System)
	if _, err := noService.onMessagesTranslateRichMessage(ctx, &tg.MessagesTranslateRichMessageRequest{ToLang: "en"}); !tgerr.Is(err, "TRANSLATIONS_DISABLED") {
		t.Fatalf("nil translation err = %v, want TRANSLATIONS_DISABLED", err)
	}
	r := New(Config{}, Deps{Translation: &captureTranslationService{}}, zaptest.NewLogger(t), clock.System)
	empty := &tg.MessagesTranslateRichMessageRequest{ToLang: "en"}
	empty.SetPeer(&tg.InputPeerUser{UserID: 2})
	empty.SetID([]int{1})
	empty.SetText([]tg.InputRichMessageClass{&tg.InputRichMessage{Blocks: richTextBlocks()}})
	if _, err := r.onMessagesTranslateRichMessage(ctx, empty); !tgerr.Is(err, "INPUT_TEXT_EMPTY") {
		t.Fatalf("both modes err = %v, want INPUT_TEXT_EMPTY", err)
	}
	if _, err := r.onMessagesTranslateRichMessage(ctx, &tg.MessagesTranslateRichMessageRequest{ToLang: "en"}); !tgerr.Is(err, "INPUT_TEXT_EMPTY") {
		t.Fatalf("no mode err = %v, want INPUT_TEXT_EMPTY", err)
	}
	media := &tg.MessagesTranslateRichMessageRequest{ToLang: "en"}
	media.SetText([]tg.InputRichMessageClass{&tg.InputRichMessage{Blocks: []tg.PageBlockClass{
		&tg.PageBlockPhoto{PhotoID: 1, Caption: richEmptyCaption()},
	}}})
	if _, err := r.onMessagesTranslateRichMessage(ctx, media); !tgerr.Is(err, "INPUT_TEXT_EMPTY") {
		t.Fatalf("media-only rich translation err = %v, want INPUT_TEXT_EMPTY", err)
	}
}
