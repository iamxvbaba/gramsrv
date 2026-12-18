package rpc

import (
	"context"
	"testing"

	"github.com/iamxvbaba/td/tg"
	"go.uber.org/zap/zaptest"

	"telesrv/internal/domain"
)

type documentHashRPCFiles struct {
	*fakeFiles
	doc   domain.Document
	found bool
	calls int
}

func (f *documentHashRPCFiles) GetDocumentByHash(context.Context, []byte, int64, string) (domain.Document, bool, error) {
	f.calls++
	return f.doc, f.found, nil
}

func TestMessagesGetDocumentByHashOnlyReturnsPublicStickerDocuments(t *testing.T) {
	ctx := WithUserID(context.Background(), 1001)
	req := &tg.MessagesGetDocumentByHashRequest{SHA256: make([]byte, 32), Size: 10, MimeType: "application/octet-stream"}

	privateFiles := &documentHashRPCFiles{
		fakeFiles: &fakeFiles{},
		doc: domain.Document{
			ID: 41, AccessHash: 410, DCID: 2, MimeType: "application/octet-stream", Size: 10,
			Attributes: []domain.DocumentAttribute{{Kind: domain.DocAttrFilename, FileName: "private.bin"}},
		},
		found: true,
	}
	r := New(Config{}, Deps{Files: privateFiles}, zaptest.NewLogger(t), fixedClock{})
	res, err := r.onMessagesGetDocumentByHash(ctx, req)
	if err != nil {
		t.Fatalf("private getDocumentByHash: %v", err)
	}
	if empty, ok := res.(*tg.DocumentEmpty); !ok || empty.ID != 0 {
		t.Fatalf("private getDocumentByHash = %#v, want DocumentEmpty", res)
	}

	const setID = int64(4242)
	sticker := domain.Document{
		ID: 42, AccessHash: 420, DCID: 2, MimeType: "image/webp", Size: 10,
		Attributes: []domain.DocumentAttribute{{Kind: domain.DocAttrSticker, StickerSetID: setID, Alt: "smile"}},
	}
	stickerFiles := &documentHashRPCFiles{
		fakeFiles: &fakeFiles{
			sets: map[domain.StickerSetKind][]domain.StickerSet{
				domain.StickerSetKindStickers: {{ID: setID, AccessHash: 4242, ShortName: "hash_lookup_pack", Kind: domain.StickerSetKindStickers, DocumentIDs: []int64{sticker.ID}}},
			},
			docs: map[int64]domain.Document{sticker.ID: sticker},
		},
		doc:   sticker,
		found: true,
	}
	r = New(Config{}, Deps{Files: stickerFiles}, zaptest.NewLogger(t), fixedClock{})
	res, err = r.onMessagesGetDocumentByHash(ctx, req)
	if err != nil {
		t.Fatalf("sticker getDocumentByHash: %v", err)
	}
	if _, ok := res.(*tg.DocumentEmpty); ok {
		t.Fatalf("sticker getDocumentByHash = DocumentEmpty, want document %d", sticker.ID)
	}
}
