package postgres

import (
	"context"
	"strings"
	"testing"
	"time"

	"telesrv/internal/domain"
	"telesrv/internal/ton"
)

// payments.sendStarGiftOnchainOffer records an on-chain offer as a service
// message (no Stars escrow) and accepts/declines it by the message id.
func TestStarGiftOnchainOfferPostgres(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	suffix := randomSuffix(t)
	now := int(time.Now().Unix())

	users := NewUserStore(pool)
	owner := createTestUser(t, ctx, users, "+1890"+suffix+"01", "OnchainOfferOwner", "")
	buyer := createTestUser(t, ctx, users, "+1890"+suffix+"02", "OnchainOfferBuyer", "")
	ownerPeer := domain.Peer{Type: domain.PeerTypeUser, ID: owner.ID}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM star_gift_offers WHERE buyer_user_id=$1`, buyer.ID)
		_, _ = pool.Exec(ctx, `DELETE FROM ton_balances WHERE user_id=$1`, buyer.ID)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id=ANY($1::bigint[])`, []int64{owner.ID, buyer.ID})
	})

	gifts := NewStarGiftStore(pool)
	baseDocumentID := time.Now().UnixNano() & 0x7ffffffffffff000
	entry, err := gifts.CreateCatalogRevision(ctx, domain.StarGiftCatalogWrite{
		Title: "Offer " + suffix, Stars: 50, ConvertStars: 20, Enabled: true,
		Document:  collectibleTestDocument(baseDocumentID, "offer.tgs"),
		Blob:      collectibleTestBlob(baseDocumentID, "offer"),
		Animation: collectibleTestAnimation("offer.tgs"),
		Actor:     "integration", CommandID: "offer-catalog-" + suffix,
	})
	if err != nil {
		t.Fatalf("create catalog: %v", err)
	}
	revision, err := gifts.PublishCollectibleRevision(ctx, domain.StarGiftCollectibleWrite{
		GiftID: entry.Gift.ID, UpgradeStars: 100, SupplyTotal: 3, SlugPrefix: "offer-" + suffix,
		Models: []domain.StarGiftCollectibleAttribute{{
			Kind: domain.StarGiftCollectibleModel, Name: "Model", RarityKind: domain.StarGiftRarityPermille, RarityPermille: 500,
			Document:  collectibleTestDocumentPtr(baseDocumentID+1, "offer-model.tgs"),
			Blob:      collectibleTestBlobPtr(baseDocumentID+1, "offer-model"),
			Animation: collectibleTestAnimationPtr("offer-model.tgs"),
		}},
		Patterns: []domain.StarGiftCollectibleAttribute{{
			Kind: domain.StarGiftCollectiblePattern, Name: "Pattern", RarityKind: domain.StarGiftRarityPermille, RarityPermille: 500,
			Document:  collectibleTestPatternDocumentPtr(baseDocumentID+2, "offer-pattern.tgs"),
			Blob:      collectibleTestBlobPtr(baseDocumentID+2, "offer-pattern"),
			Animation: collectibleTestAnimationPtr("offer-pattern.tgs"),
		}},
		Backdrops: []domain.StarGiftCollectibleAttribute{{
			Kind: domain.StarGiftCollectibleBackdrop, Name: "Backdrop", BackdropID: 1,
			CenterColor: 0x112233, EdgeColor: 0x223344, PatternColor: 0x334455, TextColor: 0xffffff,
			RarityKind: domain.StarGiftRarityPermille, RarityPermille: 500,
		}, {
			Kind: domain.StarGiftCollectibleBackdrop, Name: "Backdrop Two", BackdropID: 2,
			CenterColor: 0x445566, EdgeColor: 0x556677, PatternColor: 0x667788, TextColor: 0xffffff,
			RarityKind: domain.StarGiftRarityPermille, RarityPermille: 500,
		}},
		Actor: "integration", CommandID: "offer-pool-" + suffix,
	})
	if err != nil {
		t.Fatalf("publish collectible: %v", err)
	}

	messages := NewMessageStore(pool)
	upgrades := NewStarGiftUpgradeStore(pool, messages)
	lifecycle := NewStarGiftLifecycleStore(pool, messages, 1_000_000)
	granted, err := upgrades.GrantUniqueStarGift(ctx, domain.AdminStarGiftGrant{
		SenderID: domain.OfficialSystemUserID, Recipient: ownerPeer,
		GiftID: entry.Gift.ID, Upgrade: true, CommandKey: "offer-grant-" + suffix, Date: now,
		ModelAttributeID: revision.Models[0].ID, PatternAttributeID: revision.Patterns[0].ID,
		BackdropAttributeID: revision.Backdrops[0].ID,
	})
	if err != nil {
		t.Fatalf("grant unique gift: %v", err)
	}
	if _, err := lifecycle.RecordStarGiftWithdrawal(ctx, domain.StarGiftWithdrawalRequest{
		UserID: owner.ID, Ref: domain.SavedStarGiftRef{Owner: ownerPeer, MsgID: granted.Saved.MsgID}, Date: now + 1,
	}, "customfragment-ton-mainnet", "offer-"+suffix, "https://example.invalid/offer/"+suffix, now+600); err != nil {
		t.Fatalf("record withdrawal: %v", err)
	}
	itemAddress := "0:" + strings.Repeat("cd", 32)
	if _, err := lifecycle.CompleteStarGiftWithdrawalOnChain(ctx, "offer-"+suffix, "0:"+strings.Repeat("ab", 32), itemAddress, now+2); err != nil {
		t.Fatalf("complete on-chain withdrawal: %v", err)
	}

	placed, err := lifecycle.SendStarGiftOnchainOffer(ctx, domain.StarGiftOfferRequest{
		BuyerUserID: buyer.ID, Owner: ownerPeer, Slug: granted.Unique.Slug,
		Price:    domain.StarGiftAmount{Currency: domain.StarGiftCurrencyTON, Amount: 100},
		Duration: 86400, RandomID: 4242, OfferID: 4242, OfferAddress: "0:" + strings.Repeat("ef", 32),
		Date: now + 3,
	})
	if err != nil {
		t.Fatalf("send on-chain offer: %v", err)
	}
	if placed.Offer.OfferMsgID <= 0 || placed.Offer.BuyerMsgID <= 0 || placed.Offer.Status != "pending" {
		t.Fatalf("placed offer = %+v, want a service-message id", placed.Offer)
	}
	if placed.Offer.OfferAddress != "0:"+strings.Repeat("ef", 32) {
		t.Fatalf("offer address = %q", placed.Offer.OfferAddress)
	}

	resolved, err := lifecycle.ResolveStarGiftOnchainOffer(ctx, domain.StarGiftResolveOfferRequest{
		OwnerUserID: owner.ID, OfferMsgID: placed.Offer.OfferMsgID, Date: now + 4,
	})
	if err != nil {
		t.Fatalf("resolve on-chain offer: %v", err)
	}
	// Accept is read-only (the client still signs); the offer row stays pending
	// until chain reconciliation, so a lost transaction is retryable.
	if resolved.Offer.Status != "pending" || resolved.Offer.OfferID != 4242 {
		t.Fatalf("resolve on-chain offer = %+v, want pending offer 4242", resolved.Offer)
	}
	if resolved.Offer.Gift.GiftAddress == "" || !sameTonAddress(t, resolved.Offer.Gift.GiftAddress, itemAddress) {
		t.Fatalf("resolved gift address = %q, want %q", resolved.Offer.Gift.GiftAddress, itemAddress)
	}
	// A decline is terminal server-side and advances the row.
	declined, err := lifecycle.ResolveStarGiftOnchainOffer(ctx, domain.StarGiftResolveOfferRequest{
		OwnerUserID: owner.ID, OfferMsgID: placed.Offer.OfferMsgID, Decline: true, Date: now + 5,
	})
	if err != nil || declined.Offer.Status != "declined" {
		t.Fatalf("decline on-chain offer = %+v err=%v", declined.Offer, err)
	}

	// Regression (P0): expiry must never refund an on-chain offer, which never
	// debited an internal balance in the first place.
	expiring, err := lifecycle.SendStarGiftOnchainOffer(ctx, domain.StarGiftOfferRequest{
		BuyerUserID: buyer.ID, Owner: ownerPeer, Slug: granted.Unique.Slug,
		Price:    domain.StarGiftAmount{Currency: domain.StarGiftCurrencyTON, Amount: 1_000_000_000},
		Duration: 120, RandomID: 4343, OfferID: 4343, OfferAddress: "0:" + strings.Repeat("ef", 32),
		Date: now + 6,
	})
	if err != nil {
		t.Fatalf("send expiring on-chain offer: %v", err)
	}
	if _, err := lifecycle.expireStarGiftOffersBatch(ctx, expiring.Offer.ExpiresAt+1, 100); err != nil {
		t.Fatalf("expire on-chain offers: %v", err)
	}
	var balance int64
	if err := pool.QueryRow(ctx, `SELECT COALESCE((SELECT balance_nanoton FROM ton_balances WHERE user_id=$1),0)`, buyer.ID).Scan(&balance); err != nil {
		t.Fatalf("read buyer ton balance: %v", err)
	}
	if balance != 0 {
		t.Fatalf("expiring an on-chain offer minted %d nanoton, want 0", balance)
	}
}

// sameTonAddress compares two TON addresses by their canonical form, since the
// store keeps the friendly (bounceable) form and the fixture uses raw form.
func sameTonAddress(t *testing.T, a, b string) bool {
	t.Helper()
	pa, err := ton.ParseAddress(a)
	if err != nil {
		t.Fatalf("parse %q: %v", a, err)
	}
	pb, err := ton.ParseAddress(b)
	if err != nil {
		t.Fatalf("parse %q: %v", b, err)
	}
	return pa.String() == pb.String()
}
