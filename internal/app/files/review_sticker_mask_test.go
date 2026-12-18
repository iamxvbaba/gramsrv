package files

import (
	"errors"
	"testing"

	"telesrv/internal/domain"
)

func TestNonMaskStickerClearsClonedMaskCoords(t *testing.T) {
	coords := &domain.StickerMaskCoords{N: 1, X: 0.25, Y: -0.5, Zoom: 1.5}
	doc := domain.Document{ID: 1, Attributes: []domain.DocumentAttribute{{
		Kind:       domain.DocAttrSticker,
		Mask:       true,
		MaskCoords: coords,
	}}}
	attached := attachStickerSetToDocument(doc, domain.StickerSet{ID: 10, AccessHash: 100, Kind: domain.StickerSetKindStickers}, "x")
	if len(attached.Attributes) != 1 {
		t.Fatalf("attached attributes = %+v", attached.Attributes)
	}
	attr := attached.Attributes[0]
	if attr.Mask || attr.MaskCoords != nil {
		t.Fatalf("non-mask clone attribute = %+v, want Mask=false and MaskCoords cleared", attr)
	}

	cleared, err := applyStickerMaskCoords(doc, domain.StickerSet{ID: 10, Kind: domain.StickerSetKindStickers}, nil)
	if err != nil {
		t.Fatalf("applyStickerMaskCoords normal set nil coords: %v", err)
	}
	if len(cleared.Attributes) != 1 || cleared.Attributes[0].Mask || cleared.Attributes[0].MaskCoords != nil {
		t.Fatalf("cleared normal set doc = %+v, want mask state removed", cleared.Attributes)
	}
	if _, err := applyStickerMaskCoords(doc, domain.StickerSet{ID: 10, Kind: domain.StickerSetKindStickers}, coords); !errors.Is(err, domain.ErrStickerSetMaskCoordsInvalid) {
		t.Fatalf("normal set with non-nil coords err = %v, want ErrStickerSetMaskCoordsInvalid", err)
	}
}
