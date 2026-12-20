package rpc

import (
	"context"
	"testing"

	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tgerr"

	"telesrv/internal/domain"
)

func TestBusinessIntroStickerRequiresMatchingAccessHash(t *testing.T) {
	ctx := context.Background()
	files := &fakeFiles{docs: map[int64]domain.Document{
		301: {ID: 301, AccessHash: 31, DCID: 2, MimeType: "application/x-tgsticker", Size: 64,
			Attributes: []domain.DocumentAttribute{{Kind: domain.DocAttrSticker, Alt: "🙂"}}},
	}}
	r := &Router{deps: Deps{Files: files}}

	introWithSticker := func(sticker tg.InputDocumentClass) *tg.AccountUpdateBusinessIntroRequest {
		req := &tg.AccountUpdateBusinessIntroRequest{}
		input := tg.InputBusinessIntro{Title: "Title", Description: "Description"}
		if sticker != nil {
			input.SetSticker(sticker)
		}
		req.SetIntro(input)
		return req
	}

	for _, tc := range []struct {
		name    string
		sticker tg.InputDocumentClass
		want    string
	}{
		{name: "zero access hash", sticker: &tg.InputDocument{ID: 301}, want: "DOCUMENT_INVALID"},
		{name: "wrong access hash", sticker: &tg.InputDocument{ID: 301, AccessHash: 32}, want: "DOCUMENT_INVALID"},
		{name: "missing document", sticker: &tg.InputDocument{ID: 302, AccessHash: 32}, want: "DOCUMENT_INVALID"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := r.domainBusinessIntro(ctx, introWithSticker(tc.sticker)); !tgerr.Is(err, tc.want) {
				t.Fatalf("domainBusinessIntro err = %v, want %s", err, tc.want)
			}
		})
	}

	intro, err := r.domainBusinessIntro(ctx, introWithSticker(&tg.InputDocument{ID: 301, AccessHash: 31}))
	if err != nil {
		t.Fatalf("valid business intro: %v", err)
	}
	if intro == nil || intro.StickerDocumentID != 301 {
		t.Fatalf("valid business intro = %+v, want sticker 301", intro)
	}
}
