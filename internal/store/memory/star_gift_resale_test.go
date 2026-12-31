package memory

import (
	"context"
	"slices"
	"testing"
	"time"

	"telesrv/internal/domain"
)

// resaleStore seeds four collectibles across two catalog gifts, one of them
// listed only for TON, so the merged marketplace filters can be exercised.
func resaleStore() *StarGiftStore {
	store := NewStarGiftStore()
	store.SeedUnique(domain.UniqueStarGift{ID: 1, GiftID: 100, Num: 10, Title: "Cake", Slug: "cake-1", CreatedAt: time.Unix(1000, 0)})
	store.SeedUnique(domain.UniqueStarGift{ID: 2, GiftID: 100, Num: 11, Title: "Cake", Slug: "cake-2", CreatedAt: time.Unix(1002, 0)})
	store.SeedUnique(domain.UniqueStarGift{ID: 3, GiftID: 200, Num: 12, Title: "Rocket", Slug: "rocket-1", CreatedAt: time.Unix(1001, 0)})
	store.SeedUnique(domain.UniqueStarGift{ID: 4, GiftID: 200, Num: 13, Title: "Rocket", Slug: "rocket-2", CreatedAt: time.Unix(1003, 0)})
	store.SeedListings(1, []domain.StarGiftAmount{{Currency: domain.StarGiftCurrencyStars, Amount: 500}})
	store.SeedListings(2, []domain.StarGiftAmount{{Currency: domain.StarGiftCurrencyStars, Amount: 300}})
	store.SeedListings(3, []domain.StarGiftAmount{{Currency: domain.StarGiftCurrencyStars, Amount: 700}})
	store.SeedListings(4, []domain.StarGiftAmount{{Currency: domain.StarGiftCurrencyTON, Amount: 400}})
	return store
}

func resaleGiftIDs(page domain.StarGiftResalePage) []int64 {
	out := make([]int64, 0, len(page.Gifts))
	for _, gift := range page.Gifts {
		out = append(out, gift.ID)
	}
	return out
}

func TestStarGiftResaleMergedEmptyGiftFilterListsAllGifts(t *testing.T) {
	ctx := context.Background()
	store := resaleStore()
	page, err := store.ListResaleStarGifts(ctx, domain.StarGiftResaleFilter{Limit: 10})
	if err != nil {
		t.Fatalf("list all gifts: %v", err)
	}
	if page.Count != 4 || len(page.Gifts) != 4 {
		t.Fatalf("count=%d gifts=%d, want 4", page.Count, len(page.Gifts))
	}
	if !slices.Equal(resaleGiftIDs(page), []int64{4, 2, 3, 1}) {
		t.Fatalf("recent order = %v, want [4 2 3 1]", resaleGiftIDs(page))
	}
	if page.NextOffset != "" {
		t.Fatalf("next offset = %q, want empty on a complete page", page.NextOffset)
	}
}

func TestStarGiftResaleMergedGiftIDsFilter(t *testing.T) {
	ctx := context.Background()
	store := resaleStore()
	for _, tc := range []struct {
		name string
		ids  []int64
		want []int64
	}{
		{name: "single gift id", ids: []int64{100}, want: []int64{2, 1}},
		{name: "multiple gift ids", ids: []int64{100, 200}, want: []int64{4, 2, 3, 1}},
		{name: "unknown gift id", ids: []int64{999}, want: []int64{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page, err := store.ListResaleStarGifts(ctx, domain.StarGiftResaleFilter{GiftIDs: tc.ids, Limit: 10})
			if err != nil {
				t.Fatalf("list gifts %v: %v", tc.ids, err)
			}
			if !slices.Equal(resaleGiftIDs(page), tc.want) {
				t.Fatalf("gift ids %v = %v, want %v", tc.ids, resaleGiftIDs(page), tc.want)
			}
		})
	}
	// The legacy single GiftID field still narrows to one gift.
	legacy, err := store.ListResaleStarGifts(ctx, domain.StarGiftResaleFilter{GiftID: 200, Limit: 10})
	if err != nil {
		t.Fatalf("legacy gift id: %v", err)
	}
	if !slices.Equal(resaleGiftIDs(legacy), []int64{4, 3}) {
		t.Fatalf("legacy gift 200 = %v, want [4 3]", resaleGiftIDs(legacy))
	}
}

func TestStarGiftResaleMergedQueryMatchesTitleAndSlug(t *testing.T) {
	ctx := context.Background()
	store := resaleStore()
	page, err := store.ListResaleStarGifts(ctx, domain.StarGiftResaleFilter{Query: "ROCK", Limit: 10})
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if !slices.Equal(resaleGiftIDs(page), []int64{4, 3}) {
		t.Fatalf("query ROCK = %v, want [4 3]", resaleGiftIDs(page))
	}
	bySlug, err := store.ListResaleStarGifts(ctx, domain.StarGiftResaleFilter{Query: "cake-2", Limit: 10})
	if err != nil {
		t.Fatalf("slug query: %v", err)
	}
	if !slices.Equal(resaleGiftIDs(bySlug), []int64{2}) {
		t.Fatalf("query cake-2 = %v, want [2]", resaleGiftIDs(bySlug))
	}
	none, err := store.ListResaleStarGifts(ctx, domain.StarGiftResaleFilter{Query: "absent", Limit: 10})
	if err != nil {
		t.Fatalf("empty query: %v", err)
	}
	if len(none.Gifts) != 0 || none.Count != 0 {
		t.Fatalf("query absent = %v, want an empty page", resaleGiftIDs(none))
	}
}

func TestStarGiftResaleMergedSortDescendingReversesOrder(t *testing.T) {
	ctx := context.Background()
	store := resaleStore()
	asc, err := store.ListResaleStarGifts(ctx, domain.StarGiftResaleFilter{SortByPrice: true, Limit: 10})
	if err != nil {
		t.Fatalf("price asc: %v", err)
	}
	if !slices.Equal(resaleGiftIDs(asc), []int64{2, 4, 1, 3}) {
		t.Fatalf("price asc = %v, want [2 4 1 3]", resaleGiftIDs(asc))
	}
	desc, err := store.ListResaleStarGifts(ctx, domain.StarGiftResaleFilter{SortByPrice: true, SortDesc: true, Limit: 10})
	if err != nil {
		t.Fatalf("price desc: %v", err)
	}
	if !slices.Equal(resaleGiftIDs(desc), []int64{3, 1, 4, 2}) {
		t.Fatalf("price desc = %v, want [3 1 4 2]", resaleGiftIDs(desc))
	}
	// The default order is "recently listed first"; sort_desc flips it ascending.
	recent, err := store.ListResaleStarGifts(ctx, domain.StarGiftResaleFilter{SortDesc: true, Limit: 10})
	if err != nil {
		t.Fatalf("recent asc: %v", err)
	}
	if !slices.Equal(resaleGiftIDs(recent), []int64{1, 3, 2, 4}) {
		t.Fatalf("recent asc = %v, want [1 3 2 4]", resaleGiftIDs(recent))
	}
}

func TestStarGiftResaleMergedPagingTerminatesBothDirections(t *testing.T) {
	ctx := context.Background()
	store := resaleStore()
	for _, desc := range []bool{false, true} {
		var got []int64
		offset := ""
		for page := 0; ; page++ {
			result, err := store.ListResaleStarGifts(ctx, domain.StarGiftResaleFilter{
				SortByPrice: true, SortDesc: desc, Limit: 1, Offset: offset,
			})
			if err != nil {
				t.Fatalf("desc=%v page %d: %v", desc, page, err)
			}
			if result.Count != 4 || len(result.Gifts) != 1 {
				t.Fatalf("desc=%v page %d = count %d gifts %d", desc, page, result.Count, len(result.Gifts))
			}
			got = append(got, result.Gifts[0].ID)
			offset = result.NextOffset
			if offset == "" {
				break
			}
			if page > 8 {
				t.Fatalf("desc=%v paging did not terminate at offset %q", desc, offset)
			}
		}
		want := []int64{2, 4, 1, 3}
		if desc {
			want = []int64{3, 1, 4, 2}
		}
		if !slices.Equal(got, want) {
			t.Fatalf("desc=%v paged = %v, want %v", desc, got, want)
		}
	}
}

func TestStarGiftResaleUnlistedCountIsOptIn(t *testing.T) {
	ctx := context.Background()
	store := resaleStore()
	store.SeedUnique(domain.UniqueStarGift{ID: 5, GiftID: 100, Num: 14, Title: "Cake", Slug: "cake-3", CreatedAt: time.Unix(1004, 0)})
	store.SeedUnique(domain.UniqueStarGift{ID: 6, GiftID: 100, Num: 15, Title: "Cake", Slug: "cake-4", CreatedAt: time.Unix(1005, 0)})
	store.SeedUnique(domain.UniqueStarGift{ID: 7, GiftID: 200, Num: 16, Title: "Rocket", Slug: "rocket-3", CreatedAt: time.Unix(1006, 0)})
	plain, err := store.ListResaleStarGifts(ctx, domain.StarGiftResaleFilter{Limit: 10})
	if err != nil {
		t.Fatalf("list without count: %v", err)
	}
	if plain.UnlistedCount != 0 {
		t.Fatalf("unlisted_count without opt-in = %d, want 0", plain.UnlistedCount)
	}
	withCount, err := store.ListResaleStarGifts(ctx, domain.StarGiftResaleFilter{GiftID: 100, Limit: 10, WithUnlistedCount: true})
	if err != nil {
		t.Fatalf("list with count: %v", err)
	}
	if withCount.UnlistedCount != 2 {
		t.Fatalf("unlisted_count for gift 100 = %d, want 2", withCount.UnlistedCount)
	}
	all, err := store.ListResaleStarGifts(ctx, domain.StarGiftResaleFilter{Limit: 10, WithUnlistedCount: true})
	if err != nil {
		t.Fatalf("list all with count: %v", err)
	}
	if all.UnlistedCount != 3 {
		t.Fatalf("unlisted_count for all gifts = %d, want 3", all.UnlistedCount)
	}
}

func TestStarGiftResaleMergedStarsOnlyAndBounds(t *testing.T) {
	ctx := context.Background()
	store := resaleStore()
	stars, err := store.ListResaleStarGifts(ctx, domain.StarGiftResaleFilter{StarsOnly: true, Limit: 10})
	if err != nil {
		t.Fatalf("stars only: %v", err)
	}
	if !slices.Equal(resaleGiftIDs(stars), []int64{2, 3, 1}) {
		t.Fatalf("stars only = %v, want [2 3 1] (TON listing excluded)", resaleGiftIDs(stars))
	}
	if _, err := store.ListResaleStarGifts(ctx, domain.StarGiftResaleFilter{Limit: 0}); err == nil {
		t.Fatal("limit 0 err = nil, want an error")
	}
	if _, err := store.ListResaleStarGifts(ctx, domain.StarGiftResaleFilter{Limit: domain.MaxSavedStarGiftsLimit + 1}); err == nil {
		t.Fatal("oversized limit err = nil, want an error")
	}
	oversized := make([]int64, domain.MaxStarGiftResaleGiftIDs+1)
	for i := range oversized {
		oversized[i] = int64(i + 1)
	}
	if _, err := store.ListResaleStarGifts(ctx, domain.StarGiftResaleFilter{GiftIDs: oversized, Limit: 10}); err == nil {
		t.Fatal("oversized gift_ids err = nil, want an error")
	}
}
