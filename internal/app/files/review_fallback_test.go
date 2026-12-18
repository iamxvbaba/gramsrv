package files

import (
	"context"
	"crypto/sha256"
	"testing"

	"telesrv/internal/domain"
)

func TestCreateDocumentFromUploadFreshDistinguishesReplay(t *testing.T) {
	ctx := context.Background()
	media := newFakeMediaStore()
	svc, _ := newUploadPartTestService(t, media, domain.UploadPartQuota{})
	file := domain.UploadedFileRef{OwnerUserID: 10, FileID: 301, Parts: 1, Name: "fresh.bin"}
	if _, err := svc.SaveFilePart(ctx, file.OwnerUserID, file.FileID, 0, []byte("fresh-document-body")); err != nil {
		t.Fatalf("SaveFilePart: %v", err)
	}
	spec := domain.DocumentSpec{MimeType: "application/octet-stream"}
	doc, fresh, err := svc.CreateDocumentFromUploadFresh(ctx, file, spec)
	if err != nil || !fresh || doc.ID == 0 {
		t.Fatalf("first materialization = doc %+v fresh=%v err=%v, want fresh document", doc, fresh, err)
	}
	replayed, fresh, err := svc.CreateDocumentFromUploadFresh(ctx, file, spec)
	if err != nil || fresh || replayed.ID != doc.ID {
		t.Fatalf("replay = doc %+v fresh=%v err=%v, want existing doc %d with fresh=false", replayed, fresh, err, doc.ID)
	}
}

func TestGetDocumentByHashFallbackWorksForMemoryMediaStore(t *testing.T) {
	ctx := context.Background()
	media := newFakeMediaStore()
	svc := NewService(media, nil, 2)
	const setID = int64(700)
	if err := media.PutStickerSet(ctx, domain.StickerSet{
		ID: setID, AccessHash: 7001, ShortName: "fallback_hash_pack", Kind: domain.StickerSetKindStickers,
		DocumentIDs: []int64{777},
	}); err != nil {
		t.Fatalf("put sticker set: %v", err)
	}
	doc := domain.Document{
		ID: 777, AccessHash: 77, DCID: 2, MimeType: "image/webp", Size: 4,
		Attributes: []domain.DocumentAttribute{{Kind: domain.DocAttrSticker, StickerSetID: setID, Alt: "🙂"}},
	}
	if err := media.PutDocument(ctx, doc); err != nil {
		t.Fatalf("put document: %v", err)
	}
	digest := sha256.Sum256([]byte("data"))
	// A missing earlier candidate must not hide the existing public sticker.
	svc.rememberDocumentHash(digest[:], 4, "image/webp", 999)
	svc.rememberDocumentHash(digest[:], 4, "image/webp", doc.ID)
	got, found, err := svc.GetDocumentByHash(ctx, digest[:], 4, "image/webp")
	if err != nil || !found || got.ID != doc.ID {
		t.Fatalf("GetDocumentByHash fallback = %+v found=%v err=%v, want document %d", got, found, err, doc.ID)
	}
	wrong := digest
	wrong[0] ^= 0xff
	if _, found, err := svc.GetDocumentByHash(ctx, wrong[:], 4, "image/webp"); err != nil || found {
		t.Fatalf("GetDocumentByHash wrong digest = found:%v err:%v, want not found", found, err)
	}
	// Private non-sticker uploads are never exposed through the hash lookup.
	privateDigest := sha256.Sum256([]byte("private"))
	privateDoc := domain.Document{ID: 778, AccessHash: 78, DCID: 2, MimeType: "application/octet-stream", Size: 7,
		Attributes: []domain.DocumentAttribute{{Kind: domain.DocAttrFilename, FileName: "private.bin"}}}
	if err := media.PutDocument(ctx, privateDoc); err != nil {
		t.Fatalf("put private document: %v", err)
	}
	svc.rememberDocumentHash(privateDigest[:], 7, "application/octet-stream", privateDoc.ID)
	if _, found, err := svc.GetDocumentByHash(ctx, privateDigest[:], 7, "application/octet-stream"); err != nil || found {
		t.Fatalf("private GetDocumentByHash = found:%v err:%v, want not found", found, err)
	}
	// A discarded candidate is dropped from the fallback index.
	svc.forgetDocumentHashDocument(doc.ID)
	if _, found, err := svc.GetDocumentByHash(ctx, digest[:], 4, "image/webp"); err != nil || found {
		t.Fatalf("discarded GetDocumentByHash = found:%v err:%v, want not found", found, err)
	}
	svc.rememberDocumentHash(digest[:], 4, "image/webp", doc.ID)
	// A backend with the native capability (PostgreSQL) answers through its
	// indexed query instead of the fallback map.
	native := &nativeDocumentHashMediaStore{fakeMediaStore: media}
	nativeSvc := NewService(native, nil, 2)
	if _, found, err := nativeSvc.GetDocumentByHash(ctx, digest[:], 4, "image/webp"); err != nil || !found {
		t.Fatalf("native GetDocumentByHash = found:%v err=%v, want found", found, err)
	}
}

type nativeDocumentHashMediaStore struct {
	*fakeMediaStore
}

func (s *nativeDocumentHashMediaStore) GetDocumentByHash(ctx context.Context, digest []byte, size int64, mimeType string) (domain.Document, bool, error) {
	doc, found, err := s.fakeMediaStore.GetDocument(ctx, 777)
	return doc, found, err
}
