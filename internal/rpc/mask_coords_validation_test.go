package rpc

import (
	"math"
	"testing"

	"github.com/iamxvbaba/td/tg"
)

func TestValidateDocumentAttributeMaskCoords(t *testing.T) {
	stickerWithCoords := func(coords tg.MaskCoords) []tg.DocumentAttributeClass {
		attr := &tg.DocumentAttributeSticker{
			Alt:        "x",
			Stickerset: &tg.InputStickerSetEmpty{},
		}
		attr.SetMaskCoords(coords)
		return []tg.DocumentAttributeClass{attr}
	}
	valid := stickerWithCoords(tg.MaskCoords{N: 2, X: 10, Y: -5, Zoom: 1.5})
	if err := validateDocumentAttributeMaskCoords(valid); err != nil {
		t.Fatalf("valid mask coords rejected: %v", err)
	}
	attrs := domainDocumentAttributes(valid)
	if len(attrs) != 1 || attrs[0].MaskCoords == nil || !attrs[0].Mask {
		t.Fatalf("domain attrs = %+v, want mask coords with Mask=true", attrs)
	}
	for _, bad := range []tg.MaskCoords{
		{N: 0, X: math.NaN(), Y: 0, Zoom: 1},
		{N: 0, X: 0, Y: math.Inf(1), Zoom: 1},
		{N: 9, X: 0, Y: 0, Zoom: 1},
		{N: 0, X: 0, Y: 0, Zoom: 0},
		{N: 0, X: 1000, Y: 0, Zoom: 1},
	} {
		if err := validateDocumentAttributeMaskCoords(stickerWithCoords(bad)); err == nil {
			t.Fatalf("invalid mask coords %+v accepted", bad)
		}
	}
}
