package rpc

import (
	"testing"

	"github.com/iamxvbaba/td/bin"
	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tlprofile"

	"telesrv/internal/domain"
)

func TestStarGiftProjectionDropsElapsedLockedUntilDate(t *testing.T) {
	gift := domain.StarGift{
		ID: 8201, Stars: 100, ConvertStars: 85, LockedUntilDate: 1750000000,
	}
	tests := []struct {
		name    string
		now     int64
		wantSet bool
	}{
		{name: "future lock date stays advertised", now: 1740000000, wantSet: true},
		{name: "elapsed lock date is dropped so the client unblocks the gift", now: 1750000001, wantSet: false},
		{name: "lock date exactly at now is dropped", now: 1750000000, wantSet: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			projected := tgStarGift(gift, test.now)
			value, ok := projected.GetLockedUntilDate()
			if ok != test.wantSet {
				t.Fatalf("locked_until_date set = %v (value %d), want %v", ok, value, test.wantSet)
			}
		})
	}
}

func TestStarGiftProjectionPublishesResaleCountOnlyWithFloor(t *testing.T) {
	// availability_resale gates the client's "resale from <resell_min_stars>"
	// picker row. The two fields share TL flag 4, so they always travel together:
	// a count without a Stars floor (a TON-only market, or every Stars listing
	// above the display cap) used to render as "from 0 stars". Leave the shared
	// flag unset when there is no Stars floor at all.
	base := domain.StarGift{ID: 8101, Stars: 100, ConvertStars: 80}
	tests := []struct {
		name       string
		resale     int64
		minStars   int64
		wantResale bool
		wantFloor  bool
	}{
		{name: "stars market", resale: 2, minStars: 500, wantResale: true, wantFloor: true},
		{name: "ton only market", resale: 1, minStars: 0},
		{name: "floor sets the shared flag", resale: 0, minStars: 500, wantResale: true, wantFloor: true},
		{name: "no resale", resale: 0, minStars: 0},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			gift := base
			gift.AvailabilityResale = test.resale
			gift.ResellMinStars = test.minStars
			projected := tgStarGift(gift, 0)
			resale, hasResale := projected.GetAvailabilityResale()
			floor, hasFloor := projected.GetResellMinStars()
			if hasResale != test.wantResale {
				t.Fatalf("availability_resale set = %v (value %d), want %v", hasResale, resale, test.wantResale)
			}
			if hasFloor != test.wantFloor {
				t.Fatalf("resell_min_stars set = %v (value %d), want %v", hasFloor, floor, test.wantFloor)
			}
			if hasResale && resale != test.resale {
				t.Fatalf("availability_resale = %d, want %d", resale, test.resale)
			}
			if hasFloor && floor != test.minStars {
				t.Fatalf("resell_min_stars = %d, want %d", floor, test.minStars)
			}
		})
	}
}

func TestStarGiftResalePairOnTheWire(t *testing.T) {
	// Round-trip the canonical profile: availability_resale and resell_min_stars
	// share TL flag 4, so the wire either carries both or neither.
	roundTrip := func(t *testing.T, gift *tg.StarGift) *tg.StarGift {
		t.Helper()
		wire := &bin.Buffer{}
		if err := tlprofile.EncodeObject(tlprofile.ProfileCanonical, gift, wire); err != nil {
			t.Fatalf("encode: %v", err)
		}
		decoded, err := tlprofile.DecodeObject(tlprofile.ProfileCanonical, &bin.Buffer{Buf: wire.Buf}, tlprofile.Limits{})
		if err != nil {
			t.Fatalf("decode: %v", err)
		}
		out, ok := decoded.(*tg.StarGift)
		if !ok {
			t.Fatalf("decoded %T, want *tg.StarGift", decoded)
		}
		return out
	}

	tonOnly := roundTrip(t, tgStarGift(domain.StarGift{
		ID: 8102, Stars: 100, ConvertStars: 80, AvailabilityResale: 1, ResellMinStars: 0,
	}, 0))
	if _, ok := tonOnly.GetAvailabilityResale(); ok {
		t.Fatal("availability_resale reached the wire without a Stars floor")
	}
	if _, ok := tonOnly.GetResellMinStars(); ok {
		t.Fatal("resell_min_stars reached the wire without a Stars floor")
	}

	starsMarket := roundTrip(t, tgStarGift(domain.StarGift{
		ID: 8103, Stars: 100, ConvertStars: 80, AvailabilityResale: 2, ResellMinStars: 500,
	}, 0))
	if resale, ok := starsMarket.GetAvailabilityResale(); !ok || resale != 2 {
		t.Fatalf("availability_resale = %d set=%v, want 2", resale, ok)
	}
	if floor, ok := starsMarket.GetResellMinStars(); !ok || floor != 500 {
		t.Fatalf("resell_min_stars = %d set=%v, want 500", floor, ok)
	}
}

func TestStarGiftCatalogProjectionKeepsSaleDatesBehindSoldOutFlag(t *testing.T) {
	base := domain.StarGift{
		ID:            8001,
		RevisionID:    9001,
		Stars:         100,
		ConvertStars:  85,
		Title:         "Fresh Socks",
		FirstSaleDate: 100,
		LastSaleDate:  200,
		Sticker: domain.Document{
			ID:         700,
			AccessHash: 7,
			DCID:       2,
			MimeType:   "application/x-tgsticker",
			Attributes: []domain.DocumentAttribute{{Kind: domain.DocAttrSticker}},
		},
	}

	tests := []struct {
		name         string
		gift         domain.StarGift
		wantSoldOut  bool
		wantSaleDate bool
	}{
		{name: "unlimited live gift with operational sale history", gift: base},
		{name: "limited live gift", gift: func() domain.StarGift {
			gift := base
			gift.Limited = true
			gift.AvailabilityRemains = 9
			gift.AvailabilityTotal = 10
			return gift
		}()},
		{name: "sold out gift", gift: func() domain.StarGift {
			gift := base
			gift.Limited = true
			gift.SoldOut = true
			gift.AvailabilityTotal = 10
			return gift
		}(), wantSoldOut: true, wantSaleDate: true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			for _, profile := range []tlprofile.Profile{
				tlprofile.Profile225,
				tlprofile.Profile226,
				tlprofile.Profile227,
				tlprofile.Profile228,
			} {
				response := &tg.PaymentsStarGifts{
					Hash:  1,
					Gifts: []tg.StarGiftClass{tgStarGift(test.gift, 0)},
					Chats: []tg.ChatClass{},
					Users: []tg.UserClass{},
				}
				wire := &bin.Buffer{}
				if err := tlprofile.EncodeObject(profile, response, wire); err != nil {
					t.Fatalf("encode Layer %d catalog: %v", profile, err)
				}
				decodedObject, err := tlprofile.DecodeObject(profile, &bin.Buffer{Buf: wire.Buf}, tlprofile.Limits{})
				if err != nil {
					t.Fatalf("decode Layer %d catalog: %v", profile, err)
				}
				decoded, ok := decodedObject.(*tg.PaymentsStarGifts)
				if !ok || len(decoded.Gifts) != 1 {
					t.Fatalf("decode Layer %d catalog = %T %#v", profile, decodedObject, decodedObject)
				}
				gift, ok := decoded.Gifts[0].(*tg.StarGift)
				if !ok {
					t.Fatalf("decode Layer %d gift = %T", profile, decoded.Gifts[0])
				}
				if gift.SoldOut != test.wantSoldOut {
					t.Fatalf("Layer %d sold_out = %v, want %v", profile, gift.SoldOut, test.wantSoldOut)
				}
				first, firstSet := gift.GetFirstSaleDate()
				last, lastSet := gift.GetLastSaleDate()
				if firstSet != test.wantSaleDate || lastSet != test.wantSaleDate {
					t.Fatalf("Layer %d sale date flags = (%v,%v), want %v", profile, firstSet, lastSet, test.wantSaleDate)
				}
				if test.wantSaleDate && (first != test.gift.FirstSaleDate || last != test.gift.LastSaleDate) {
					t.Fatalf("Layer %d sale dates = (%d,%d), want (%d,%d)", profile, first, last, test.gift.FirstSaleDate, test.gift.LastSaleDate)
				}
			}
		})
	}
}
