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
	doc := domain.Document{ID: 777, AccessHash: 77, DCID: 2, MimeType: "image/jpeg", Size: 4}
	if err := media.PutDocument(ctx, doc); err != nil {
		t.Fatalf("put document: %v", err)
	}
	digest := sha256.Sum256([]byte("data"))
	svc.rememberDocumentHash(digest[:], 4, "image/jpeg", doc.ID)
	got, found, err := svc.GetDocumentByHash(ctx, digest[:], 4, "image/jpeg")
	if err != nil || !found || got.ID != doc.ID {
		t.Fatalf("GetDocumentByHash fallback = %+v found=%v err=%v, want document %d", got, found, err, doc.ID)
	}
	wrong := digest
	wrong[0] ^= 0xff
	if _, found, err := svc.GetDocumentByHash(ctx, wrong[:], 4, "image/jpeg"); err != nil || found {
		t.Fatalf("GetDocumentByHash wrong digest = found:%v err:%v, want not found", found, err)
	}
	// A backend with the native capability (PostgreSQL) answers through its
	// indexed query instead of the fallback map.
	native := &nativeDocumentHashMediaStore{fakeMediaStore: media}
	nativeSvc := NewService(native, nil, 2)
	if _, found, err := nativeSvc.GetDocumentByHash(ctx, digest[:], 4, "image/jpeg"); err != nil || !found {
		t.Fatalf("native GetDocumentByHash = found:%v err:%v, want found", found, err)
	}
}

type nativeDocumentHashMediaStore struct {
	*fakeMediaStore
}

func (s *nativeDocumentHashMediaStore) GetDocumentByHash(ctx context.Context, digest []byte, size int64, mimeType string) (domain.Document, bool, error) {
	doc, found, err := s.fakeMediaStore.GetDocument(ctx, 777)
	return doc, found, err
}
