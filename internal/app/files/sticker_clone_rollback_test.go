package files

import (
	"context"
	"errors"
	"strings"
	"testing"

	"telesrv/internal/domain"
)

func TestAddStickerToSetRollsBackClonedBlobsWhenValidationFails(t *testing.T) {
	ctx := context.Background()
	const sourceID, sourceSetID = int64(401), int64(500)
	source := domain.Document{
		ID: sourceID, AccessHash: 4001, DCID: 2, MimeType: "image/webp", Size: 4,
		Attributes: []domain.DocumentAttribute{
			{Kind: domain.DocAttrSticker, StickerSetID: sourceSetID, StickerSetAccessHash: 5001, Alt: "smile"},
			{Kind: domain.DocAttrImageSize, W: 100, H: 100},
		},
	}
	media := &fakeMediaStore{
		blobs: map[string]domain.FileBlob{
			"doc:401": {LocationKey: "doc:401", Size: 4, MimeType: "image/webp", SHA256: []byte{1, 2, 3, 4}},
		},
		docs: map[int64]domain.Document{
			sourceID: source,
			402: {ID: 402, AccessHash: 4002, DCID: 2, MimeType: "image/webp", Size: 4,
				Attributes: []domain.DocumentAttribute{{Kind: domain.DocAttrSticker, Alt: "other"}, {Kind: domain.DocAttrImageSize, W: 100, H: 100}}},
		},
		sets: map[int64]domain.StickerSet{
			sourceSetID: {ID: sourceSetID, AccessHash: 5001, ShortName: "source_pack", Title: "Source", Kind: domain.StickerSetKindStickers, Count: 1, DocumentIDs: []int64{sourceID}},
		},
	}
	svc := NewService(media, nil, 2)
	target, _, err := svc.CreateStickerSet(ctx, domain.CreateStickerSetRequest{
		CreatorUserID: 1000000001, Title: "Target", ShortName: "target_pack", Kind: domain.StickerSetKindStickers,
		Items: []domain.StickerSetItemInput{{DocumentID: 402, DocumentAccessHash: 4002, Emoji: "smile"}},
	})
	if err != nil {
		t.Fatalf("create target set: %v", err)
	}
	before := map[string]struct{}{}
	for key := range media.blobs {
		before[key] = struct{}{}
	}
	_, _, err = svc.AddStickerToSet(ctx, 1000000001, domain.StickerSetRef{Kind: domain.StickerSetRefByID, ID: target.ID, AccessHash: target.AccessHash}, domain.StickerSetItemInput{
		DocumentID: sourceID, DocumentAccessHash: 4001, Emoji: "",
	})
	if !errors.Is(err, domain.ErrStickerSetEmojiInvalid) {
		t.Fatalf("add with invalid emoji err = %v, want ErrStickerSetEmojiInvalid", err)
	}
	if len(media.blobs) != len(before) {
		t.Fatalf("blobs after failed add = %v, want original keys only", media.blobs)
	}
	for key := range media.blobs {
		if _, ok := before[key]; !ok || strings.HasPrefix(key, "doc:") && key != "doc:401" {
			t.Fatalf("unexpected leaked blob %q after failed add", key)
		}
	}
}

func TestCreateStickerSetRollsBackClonedBlobsWhenMaskCoordsInvalid(t *testing.T) {
	ctx := context.Background()
	const sourceID, sourceSetID = int64(411), int64(510)
	source := domain.Document{
		ID: sourceID, AccessHash: 4101, DCID: 2, MimeType: "image/webp", Size: 4,
		Attributes: []domain.DocumentAttribute{
			{Kind: domain.DocAttrSticker, StickerSetID: sourceSetID, StickerSetAccessHash: 5101, Alt: "smile"},
			{Kind: domain.DocAttrImageSize, W: 100, H: 100},
		},
	}
	media := &fakeMediaStore{
		blobs: map[string]domain.FileBlob{
			"doc:411": {LocationKey: "doc:411", Size: 4, MimeType: "image/webp", SHA256: []byte{1, 2, 3, 4}},
		},
		docs: map[int64]domain.Document{sourceID: source},
		sets: map[int64]domain.StickerSet{
			sourceSetID: {ID: sourceSetID, AccessHash: 5101, ShortName: "source_mask_pack", Title: "Source", Kind: domain.StickerSetKindStickers, Count: 1, DocumentIDs: []int64{sourceID}},
		},
	}
	svc := NewService(media, nil, 2)
	_, _, err := svc.CreateStickerSet(ctx, domain.CreateStickerSetRequest{
		CreatorUserID: 1000000001, Title: "Masks", ShortName: "mask_pack", Kind: domain.StickerSetKindMasks,
		Items: []domain.StickerSetItemInput{{
			DocumentID: sourceID, DocumentAccessHash: 4101, Emoji: "smile",
			MaskCoords: &domain.StickerMaskCoords{N: 1, X: 200, Y: 0, Zoom: 1},
		}},
	})
	if !errors.Is(err, domain.ErrStickerSetMaskCoordsInvalid) {
		t.Fatalf("create with invalid mask coords err = %v, want ErrStickerSetMaskCoordsInvalid", err)
	}
	if len(media.blobs) != 1 {
		t.Fatalf("blobs after failed create = %v, want only source blob", media.blobs)
	}
	if _, ok := media.blobs["doc:411"]; !ok {
		t.Fatalf("source blob was deleted: %v", media.blobs)
	}
}
