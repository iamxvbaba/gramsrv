package stargifts

import (
	"context"
	"embed"
	"fmt"

	"telesrv/internal/domain"
)

//go:embed starter/*.json
var starterAssets embed.FS

var starterGifts = []struct {
	name, asset string
	stars       int64
}{
	{"Heart", "heart", 15},
	{"Teddy Bear", "bear", 15},
	{"Gift Box", "box", 25},
	{"Birthday Cake", "cake", 50},
	{"Ring", "ring", 100},
	{"Trophy", "trophy", 100},
	{"Rose", "rose", 25},
	{"Bouquet", "bouquet", 50},
	{"Diamond", "diamond", 100},
	{"Rocket", "rocket", 50},
}

// CreateStarterCatalog writes regular gifts to an empty catalog. The caller
// serializes the emptiness check and all writes in a single transaction.
func (s *Service) CreateStarterCatalog(ctx context.Context) error {
	for i, gift := range starterGifts {
		data, err := starterAssets.ReadFile("starter/" + gift.asset + ".json")
		if err != nil {
			return err
		}
		animation, err := s.PrepareAnimation(gift.asset+".json", data)
		if err != nil {
			return fmt.Errorf("prepare starter gift %s: %w", gift.name, err)
		}
		_, err = s.CreateCatalogRevision(ctx, domain.StarGiftCatalogWrite{
			Title: gift.name, Stars: gift.stars, ConvertStars: gift.stars * 4 / 5,
			Enabled: true, SortOrder: i, Animation: animation, Actor: "starter-catalog",
		})
		if err != nil {
			return fmt.Errorf("create starter gift %s: %w", gift.name, err)
		}
	}
	return nil
}
