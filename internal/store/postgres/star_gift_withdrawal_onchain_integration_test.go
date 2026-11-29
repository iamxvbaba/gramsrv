package postgres

import (
	"context"
	"strings"
	"testing"
	"time"

	"telesrv/internal/domain"
	"telesrv/internal/ton"
)

// Completing a CustomFragment export must write the addresses that were
// independently verified on TON mainnet, not the synthetic telesrv-owner /
// telesrv-gift placeholders the local path manufactures.
func TestCompleteStarGiftWithdrawalOnChainPostgres(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	suffix := randomSuffix(t)
	now := int(time.Now().Unix())

	users := NewUserStore(pool)
	owner := createTestUser(t, ctx, users, "+1991"+suffix+"01", "OnChainOwner", "")
	ownerPeer := domain.Peer{Type: domain.PeerTypeUser, ID: owner.ID}

	gifts := NewStarGiftStore(pool)
	baseDocumentID := time.Now().UnixNano() & 0x7ffffffffffff000
	entry, err := gifts.CreateCatalogRevision(ctx, domain.StarGiftCatalogWrite{
		Title: "OnChain " + suffix, Stars: 50, ConvertStars: 20, Enabled: true,
		Document:  collectibleTestDocument(baseDocumentID, "onchain.tgs"),
		Blob:      collectibleTestBlob(baseDocumentID, "onchain"),
		Animation: collectibleTestAnimation("onchain.tgs"),
		Actor:     "integration", CommandID: "onchain-catalog-" + suffix,
	})
	if err != nil {
		t.Fatalf("create catalog: %v", err)
	}
	revision, err := gifts.PublishCollectibleRevision(ctx, domain.StarGiftCollectibleWrite{
		GiftID: entry.Gift.ID, UpgradeStars: 100, SupplyTotal: 3, SlugPrefix: "onchain-" + suffix,
		Models: []domain.StarGiftCollectibleAttribute{{
			Kind: domain.StarGiftCollectibleModel, Name: "Model", RarityKind: domain.StarGiftRarityPermille, RarityPermille: 500,
			Document:  collectibleTestDocumentPtr(baseDocumentID+1, "onchain-model.tgs"),
			Blob:      collectibleTestBlobPtr(baseDocumentID+1, "onchain-model"),
			Animation: collectibleTestAnimationPtr("onchain-model.tgs"),
		}, {
			Kind: domain.StarGiftCollectibleModel, Name: "Model Two", RarityKind: domain.StarGiftRarityPermille, RarityPermille: 500,
			Document:  collectibleTestDocumentPtr(baseDocumentID+3, "onchain-model-two.tgs"),
			Blob:      collectibleTestBlobPtr(baseDocumentID+3, "onchain-model-two"),
			Animation: collectibleTestAnimationPtr("onchain-model-two.tgs"),
		}},
		Patterns: []domain.StarGiftCollectibleAttribute{{
			Kind: domain.StarGiftCollectiblePattern, Name: "Pattern", RarityKind: domain.StarGiftRarityPermille, RarityPermille: 500,
			Document:  collectibleTestPatternDocumentPtr(baseDocumentID+2, "onchain-pattern.tgs"),
			Blob:      collectibleTestBlobPtr(baseDocumentID+2, "onchain-pattern"),
			Animation: collectibleTestAnimationPtr("onchain-pattern.tgs"),
		}, {
			Kind: domain.StarGiftCollectiblePattern, Name: "Pattern Two", RarityKind: domain.StarGiftRarityPermille, RarityPermille: 500,
			Document:  collectibleTestPatternDocumentPtr(baseDocumentID+4, "onchain-pattern-two.tgs"),
			Blob:      collectibleTestBlobPtr(baseDocumentID+4, "onchain-pattern-two"),
			Animation: collectibleTestAnimationPtr("onchain-pattern-two.tgs"),
		}},
		Backdrops: []domain.StarGiftCollectibleAttribute{{
			Kind: domain.StarGiftCollectibleBackdrop, Name: "Backdrop", BackdropID: 1,
			CenterColor: 0x112233, EdgeColor: 0x223344, PatternColor: 0x334455, TextColor: 0xffffff,
			RarityKind: domain.StarGiftRarityPermille, RarityPermille: 500,
		}, {
			Kind: domain.StarGiftCollectibleBackdrop, Name: "Backdrop Two", BackdropID: 2,
			CenterColor: 0xaabbcc, EdgeColor: 0x778899, PatternColor: 0xddeeff, TextColor: 0x111111,
			RarityKind: domain.StarGiftRarityPermille, RarityPermille: 500,
		}},
		Actor: "integration", CommandID: "onchain-pool-" + suffix,
	})
	if err != nil {
		t.Fatalf("publish collectible: %v", err)
	}

	messages := NewMessageStore(pool)
	upgrades := NewStarGiftUpgradeStore(pool, messages)
	lifecycle := NewStarGiftLifecycleStore(pool, messages, 1_000_000)
	granted, err := upgrades.GrantUniqueStarGift(ctx, domain.AdminStarGiftGrant{
		SenderID: domain.OfficialSystemUserID, Recipient: ownerPeer,
		GiftID: entry.Gift.ID, Upgrade: true, CommandKey: "onchain-grant-" + suffix, Date: now,
		ModelAttributeID: revision.Models[0].ID, PatternAttributeID: revision.Patterns[0].ID,
		BackdropAttributeID: revision.Backdrops[0].ID,
	})
	if err != nil {
		t.Fatalf("grant unique gift: %v", err)
	}

	recorded, err := lifecycle.RecordStarGiftWithdrawal(ctx, domain.StarGiftWithdrawalRequest{
		UserID: owner.ID, Ref: domain.SavedStarGiftRef{Owner: ownerPeer, MsgID: granted.Saved.MsgID}, Date: now + 1,
	}, "customfragment-ton-mainnet", "withdraw-"+suffix, "https://example.invalid/withdraw/"+suffix, now+600)
	if err != nil || recorded.Status != "pending" {
		t.Fatalf("record withdrawal = %+v err %v", recorded, err)
	}

	onChainOwner := "0:" + strings.Repeat("ab", 32)
	giftAddress := "0:" + strings.Repeat("cd", 32)
	// The store canonicalises to the friendly form, matching wallet links.
	wantOwner, _ := ton.ParseAddress(onChainOwner)
	wantGift, _ := ton.ParseAddress(giftAddress)
	completed, err := lifecycle.CompleteStarGiftWithdrawalOnChain(ctx, recorded.ProviderRequestID, onChainOwner, giftAddress, now+2)
	if err != nil {
		t.Fatalf("complete on-chain withdrawal: %v", err)
	}
	if completed.Status != "completed" || completed.Gift.OwnerAddress != wantOwner.String() || completed.Gift.GiftAddress != wantGift.String() {
		t.Fatalf("completed = %+v, want owner=%s gift=%s", completed, wantOwner.String(), wantGift.String())
	}

	var ownerType, ownerAddress, giftAddrRow string
	var ownerID int64
	if err := pool.QueryRow(ctx, `SELECT COALESCE(owner_peer_type,''),COALESCE(owner_peer_id,0),owner_address,gift_address
FROM unique_star_gifts WHERE id=$1`, granted.Unique.ID).Scan(&ownerType, &ownerID, &ownerAddress, &giftAddrRow); err != nil {
		t.Fatalf("read unique gift: %v", err)
	}
	if ownerType != "" || ownerID != 0 || ownerAddress != wantOwner.String() || giftAddrRow != wantGift.String() {
		t.Fatalf("unique projection = type=%q id=%d owner=%q gift=%q", ownerType, ownerID, ownerAddress, giftAddrRow)
	}
	var lifecycleStatus string
	if err := pool.QueryRow(ctx, `SELECT lifecycle_status FROM peer_star_gifts WHERE id=$1`, granted.Saved.ID).Scan(&lifecycleStatus); err != nil {
		t.Fatalf("read saved gift: %v", err)
	}
	if lifecycleStatus != "exported" {
		t.Fatalf("saved lifecycle = %q, want exported", lifecycleStatus)
	}

	// A replay of the same completion is a no-op, not a second mutation.
	again, err := lifecycle.CompleteStarGiftWithdrawalOnChain(ctx, recorded.ProviderRequestID, onChainOwner, giftAddress, now+3)
	if err != nil || again.Gift.GiftAddress != wantGift.String() {
		t.Fatalf("replay = %+v err %v", again, err)
	}

	// Empty addresses are refused: the on-chain path must never fall back to the
	// synthetic local placeholders.
	if _, err := lifecycle.CompleteStarGiftWithdrawalOnChain(ctx, recorded.ProviderRequestID, "", giftAddress, now+4); err == nil {
		t.Fatal("empty owner address accepted")
	}
}
