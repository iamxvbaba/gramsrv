package rpc

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/iamxvbaba/td/bin"
	"github.com/iamxvbaba/td/clock"
	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tgerr"
	"github.com/iamxvbaba/td/tlprofile"
	"go.uber.org/zap/zaptest"

	"telesrv/internal/domain"
)

// mergedResaleRPCService captures the filter the merged handler builds. The
// embedded interface covers the rest of GiftsService.
type mergedResaleRPCService struct {
	GiftsService
	calls        int
	last         domain.StarGiftResaleFilter
	previewCalls int
	preview      domain.StarGiftUpgradePreview
	previewFound bool
}

func (s *mergedResaleRPCService) ListResale(_ context.Context, filter domain.StarGiftResaleFilter) (domain.StarGiftResalePage, error) {
	s.calls++
	s.last = filter
	return domain.StarGiftResalePage{}, nil
}

func (s *mergedResaleRPCService) CollectiblePreview(context.Context, int64) (domain.StarGiftUpgradePreview, bool, error) {
	s.previewCalls++
	return s.preview, s.previewFound, nil
}

func mergedResaleRouter(t *testing.T, fake *mergedResaleRPCService) *Router {
	t.Helper()
	return New(Config{}, Deps{Gifts: fake}, zaptest.NewLogger(t), clock.System)
}

// payments.getResaleStarGiftsMerged is registered and reaches the real handler
// at the canonical profile instead of the old fail-closed stub.
func TestLayer235GetResaleStarGiftsMergedServesCanonical(t *testing.T) {
	fake := &mergedResaleRPCService{}
	r := mergedResaleRouter(t, fake)
	ctx := WithUserID(context.Background(), 7)
	request := &tg.PaymentsGetResaleStarGiftsMergedRequest{Limit: 10}
	result, method := dispatchExactLayerRPCTest(t, r, ctx, tlprofile.ProfileCanonical, request)
	if method != "payments.getResaleStarGiftsMerged" {
		t.Fatalf("method = %q", method)
	}
	if _, ok := dispatchCanonicalValue(result).(*tg.PaymentsResaleStarGifts); !ok {
		t.Fatalf("result = %T, want *tg.PaymentsResaleStarGifts", dispatchCanonicalValue(result))
	}
	if fake.calls != 1 {
		t.Fatalf("ListResale calls = %d, want 1", fake.calls)
	}
}

func TestLayer235GetResaleStarGiftsMergedFilterMapping(t *testing.T) {
	model := &tg.StarGiftAttributeIDModel{DocumentID: 111}
	pattern := &tg.StarGiftAttributeIDPattern{DocumentID: 222}
	backdrop := &tg.StarGiftAttributeIDBackdrop{BackdropID: 333}
	fake := &mergedResaleRPCService{}
	r := mergedResaleRouter(t, fake)
	ctx := WithUserID(context.Background(), 7)

	request := &tg.PaymentsGetResaleStarGiftsMergedRequest{
		GiftIDs:     []int64{100, 200},
		SortByPrice: true,
		SortDesc:    true,
		StarsOnly:   true,
		Limit:       0,
	}
	request.SetQuery("  Rocket  ")
	request.SetAttributes([]tg.StarGiftAttributeIDClass{model, pattern, backdrop})
	if _, err := r.onPaymentsGetResaleStarGiftsMerged(ctx, request); err != nil {
		t.Fatalf("merged handler: %v", err)
	}
	got := fake.last
	if len(got.GiftIDs) != 2 || got.GiftIDs[0] != 100 || got.GiftIDs[1] != 200 {
		t.Fatalf("GiftIDs = %v, want [100 200]", got.GiftIDs)
	}
	if got.GiftID != 0 {
		t.Fatalf("legacy GiftID = %d, want 0 for the merged method", got.GiftID)
	}
	if !got.SortByPrice || !got.SortDesc || !got.StarsOnly {
		t.Fatalf("filter = %+v, want sort_by_price/sort_desc/stars_only", got)
	}
	if !got.WithUnlistedCount {
		t.Fatalf("filter = %+v, want unlisted_count for a gift-filtered merged page", got)
	}
	if got.Query != "Rocket" {
		t.Fatalf("Query = %q, want trimmed %q", got.Query, "Rocket")
	}
	if got.Limit != domain.MaxSavedStarGiftsLimit {
		t.Fatalf("Limit = %d, want default %d", got.Limit, domain.MaxSavedStarGiftsLimit)
	}
	if len(got.ModelIDs) != 1 || got.ModelIDs[0] != 111 ||
		len(got.PatternIDs) != 1 || got.PatternIDs[0] != 222 ||
		len(got.BackdropIDs) != 1 || got.BackdropIDs[0] != 333 {
		t.Fatalf("attributes = models %v patterns %v backdrops %v", got.ModelIDs, got.PatternIDs, got.BackdropIDs)
	}
}

// An empty gift_ids vector lists across every gift: the handler leaves both
// filters at zero value.
func TestLayer235GetResaleStarGiftsMergedAllGiftsHasNoGiftFilter(t *testing.T) {
	fake := &mergedResaleRPCService{}
	r := mergedResaleRouter(t, fake)
	ctx := WithUserID(context.Background(), 7)
	if _, err := r.onPaymentsGetResaleStarGiftsMerged(ctx, &tg.PaymentsGetResaleStarGiftsMergedRequest{Limit: 20}); err != nil {
		t.Fatalf("merged handler: %v", err)
	}
	if len(fake.last.GiftIDs) != 0 || fake.last.GiftID != 0 {
		t.Fatalf("gift filter = ids %v gift %d, want none", fake.last.GiftIDs, fake.last.GiftID)
	}
	if fake.last.WithUnlistedCount {
		t.Fatal("unfiltered merged page requested the full-table unlisted_count")
	}
}

func TestLayer235GetResaleStarGiftsMergedTonOnlyIsEmpty(t *testing.T) {
	fake := &mergedResaleRPCService{}
	r := mergedResaleRouter(t, fake)
	ctx := WithUserID(context.Background(), 7)
	response, err := r.onPaymentsGetResaleStarGiftsMerged(ctx, &tg.PaymentsGetResaleStarGiftsMergedRequest{TonOnly: true, Limit: 10})
	if err != nil {
		t.Fatalf("merged handler: %v", err)
	}
	if response.Count != 0 || len(response.Gifts) != 0 {
		t.Fatalf("response = %+v, want an empty page", response)
	}
	if fake.calls != 0 {
		t.Fatalf("ListResale calls = %d, want 0 for ton_only", fake.calls)
	}
}

// The attribute-cache handshake is honored when gift_ids names exactly one
// collectible pool: a stale caller hash republishes the pool's attributes and
// hash, a matching hash omits both, and multiple gift ids have no single pool to
// describe so the hash is ignored.
func TestLayer235GetResaleStarGiftsMergedAttributesHashSinglePool(t *testing.T) {
	model := collectibleRPCAttribute(domain.StarGiftCollectibleModel, 9101, "Aurora")
	newFake := func() *mergedResaleRPCService {
		return &mergedResaleRPCService{
			preview:      domain.StarGiftUpgradePreview{Revision: 7, Models: []domain.StarGiftCollectibleAttribute{model}},
			previewFound: true,
		}
	}

	t.Run("stale hash republishes attributes", func(t *testing.T) {
		r := mergedResaleRouter(t, newFake())
		request := &tg.PaymentsGetResaleStarGiftsMergedRequest{GiftIDs: []int64{100}, Limit: 10}
		request.SetAttributesHash(6)
		response, err := r.onPaymentsGetResaleStarGiftsMerged(WithUserID(context.Background(), 7), request)
		if err != nil {
			t.Fatalf("merged handler: %v", err)
		}
		if hash, ok := response.GetAttributesHash(); !ok || hash != 7 {
			t.Fatalf("attributes_hash = %d %v, want 7 true", hash, ok)
		}
		if _, ok := response.GetAttributes(); !ok {
			t.Fatal("attributes omitted, want the stale list republished")
		}
	})

	t.Run("matching hash omits the shared flag", func(t *testing.T) {
		r := mergedResaleRouter(t, newFake())
		request := &tg.PaymentsGetResaleStarGiftsMergedRequest{GiftIDs: []int64{100}, Limit: 10}
		request.SetAttributesHash(7)
		response, err := r.onPaymentsGetResaleStarGiftsMerged(WithUserID(context.Background(), 7), request)
		if err != nil {
			t.Fatalf("merged handler: %v", err)
		}
		if _, ok := response.GetAttributesHash(); ok {
			t.Fatal("response echoed attributes_hash for a matching cache")
		}
		if _, ok := response.GetAttributes(); ok {
			t.Fatal("response published attributes for a matching cache")
		}
	})

	t.Run("multiple gift ids ignore the hash", func(t *testing.T) {
		fake := newFake()
		r := mergedResaleRouter(t, fake)
		request := &tg.PaymentsGetResaleStarGiftsMergedRequest{GiftIDs: []int64{100, 200}, Limit: 10}
		request.SetAttributesHash(6)
		response, err := r.onPaymentsGetResaleStarGiftsMerged(WithUserID(context.Background(), 7), request)
		if err != nil {
			t.Fatalf("merged handler: %v", err)
		}
		if _, ok := response.GetAttributesHash(); ok {
			t.Fatal("response echoed attributes_hash without a single pool")
		}
		if fake.previewCalls != 0 {
			t.Fatalf("CollectiblePreview calls = %d, want 0 without a single pool", fake.previewCalls)
		}
	})
}

func TestLayer235GetResaleStarGiftsMergedBounds(t *testing.T) {
	fake := &mergedResaleRPCService{}
	r := mergedResaleRouter(t, fake)
	ctx := WithUserID(context.Background(), 7)

	oversizedGiftIDs := make([]int64, domain.MaxStarGiftResaleGiftIDs+1)
	for i := range oversizedGiftIDs {
		oversizedGiftIDs[i] = int64(i + 1)
	}
	oversizedAttributes := make([]tg.StarGiftAttributeIDClass, domain.MaxStarGiftResaleAttributes+1)
	for i := range oversizedAttributes {
		oversizedAttributes[i] = &tg.StarGiftAttributeIDModel{DocumentID: int64(i + 1)}
	}
	longQuery := &tg.PaymentsGetResaleStarGiftsMergedRequest{Limit: 10}
	longQuery.SetQuery(strings.Repeat("a", domain.MaxStarGiftResaleQueryRunes+1))
	tooManyAttributes := &tg.PaymentsGetResaleStarGiftsMergedRequest{Limit: 10}
	tooManyAttributes.SetAttributes(oversizedAttributes)
	for _, tc := range []struct {
		name    string
		request *tg.PaymentsGetResaleStarGiftsMergedRequest
	}{
		{name: "too many gift ids", request: &tg.PaymentsGetResaleStarGiftsMergedRequest{GiftIDs: oversizedGiftIDs, Limit: 10}},
		{name: "too many attributes", request: tooManyAttributes},
		{name: "query too long", request: longQuery},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := r.onPaymentsGetResaleStarGiftsMerged(ctx, tc.request); !tgerr.Is(err, "STARGIFT_INVALID") {
				t.Fatalf("err = %v, want STARGIFT_INVALID", err)
			}
		})
	}

	// An oversized limit is clamped, not rejected, so a legacy client still gets
	// a bounded page.
	request := &tg.PaymentsGetResaleStarGiftsMergedRequest{Limit: domain.MaxSavedStarGiftsLimit + 500}
	if _, err := r.onPaymentsGetResaleStarGiftsMerged(ctx, request); err != nil {
		t.Fatalf("oversized limit: %v", err)
	}
	if fake.last.Limit != domain.MaxSavedStarGiftsLimit {
		t.Fatalf("clamped limit = %d, want %d", fake.last.Limit, domain.MaxSavedStarGiftsLimit)
	}
}

// starGift.new is set only while the catalog entry is inside the new window and
// its insertion time is known.
func TestStarGiftNewProjection(t *testing.T) {
	now := time.Now().Unix()
	cases := []struct {
		name    string
		addedAt int
		want    bool
	}{
		{name: "unknown insertion time", addedAt: 0, want: false},
		{name: "just added", addedAt: int(now), want: true},
		{name: "inside the window", addedAt: int(now) - domain.StarGiftNewWindowSeconds + 1, want: true},
		{name: "window boundary", addedAt: int(now) - domain.StarGiftNewWindowSeconds, want: true},
		{name: "outside the window", addedAt: int(now) - domain.StarGiftNewWindowSeconds - 1, want: false},
		{name: "future insertion time", addedAt: int(now) + 60, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gift := domain.StarGift{AddedAt: tc.addedAt}
			if got := gift.IsNew(now); got != tc.want {
				t.Fatalf("IsNew(%d) = %v, want %v", now, got, tc.want)
			}
			projected := tgStarGift(gift, now)
			if projected.New != tc.want {
				t.Fatalf("projected New = %v, want %v", projected.New, tc.want)
			}
		})
	}
}

// The Layer 235 starGift.new flag survives a canonical encode/decode round trip.
func TestStarGiftNewCanonicalRoundTrip(t *testing.T) {
	now := time.Now().Unix()
	gift := tgStarGift(domain.StarGift{
		ID: 8001, Stars: 50, ConvertStars: 50, AddedAt: int(now),
		Sticker: domain.Document{ID: 700, AccessHash: 7, DCID: 2, MimeType: "application/x-tgsticker",
			Attributes: []domain.DocumentAttribute{{Kind: domain.DocAttrSticker}}},
	}, now)
	if !gift.New {
		t.Fatal("gift.New = false, want true")
	}
	wire := &bin.Buffer{}
	if err := tlprofile.EncodeObject(tlprofile.ProfileCanonical, gift, wire); err != nil {
		t.Fatalf("encode canonical starGift.new: %v", err)
	}
	decoded, err := tlprofile.DecodeObject(tlprofile.ProfileCanonical, &bin.Buffer{Buf: wire.Copy()}, tlprofile.Limits{})
	if err != nil {
		t.Fatalf("decode canonical starGift.new: %v", err)
	}
	roundTripped, ok := decoded.(*tg.StarGift)
	if !ok {
		t.Fatalf("decoded = %T, want *tg.StarGift", decoded)
	}
	if !roundTripped.New {
		t.Fatal("decoded New = false, want true")
	}
}
