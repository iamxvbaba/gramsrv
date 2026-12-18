package privacy

import (
	"context"
	"crypto/sha256"
	"testing"

	"telesrv/internal/domain"
	"telesrv/internal/store/memory"
)

func TestNoPaidMessagesTokenSaveRevokeIsAtomic(t *testing.T) {
	ctx := context.Background()
	store := memory.NewPrivacyStore()
	owner := int64(101)
	firstHash := sha256.Sum256([]byte("npm1_first"))
	secondHash := sha256.Sum256([]byte("npm1_second"))
	if err := store.SaveNoPaidMessagesToken(ctx, domain.NoPaidMessagesToken{
		OwnerUserID: owner, TokenHash: firstHash, CreatedAt: 10,
	}, false); err != nil {
		t.Fatalf("save first token: %v", err)
	}
	if err := store.SaveNoPaidMessagesToken(ctx, domain.NoPaidMessagesToken{
		OwnerUserID: owner, TokenHash: secondHash, CreatedAt: 11,
	}, true); err != nil {
		t.Fatalf("save replacement token: %v", err)
	}
	first, found, err := store.GetNoPaidMessagesToken(ctx, owner, firstHash)
	if err != nil || !found || !first.Revoked {
		t.Fatalf("first token = %+v found=%v err=%v, want revoked in the same save", first, found, err)
	}
	second, found, err := store.GetNoPaidMessagesToken(ctx, owner, secondHash)
	if err != nil || !found || second.Revoked {
		t.Fatalf("second token = %+v found=%v err=%v, want active", second, found, err)
	}
}

func TestNoPaidMessagesImportOverridesDisallowUserConflict(t *testing.T) {
	ctx := context.Background()
	store := memory.NewPrivacyStore()
	service := NewService(store, memory.NewContactStore())
	const owner, viewer = int64(101), int64(202)
	now := 1_700_000_000
	if _, err := service.SetRules(ctx, owner, domain.PrivacyKeyNoPaidMessages, []domain.PrivacyRule{
		{Kind: domain.PrivacyRuleDisallowAll},
		{Kind: domain.PrivacyRuleDisallowUsers, UserIDs: []int64{viewer}},
	}); err != nil {
		t.Fatalf("set conflicting rules: %v", err)
	}
	if allowed, err := service.CanSee(ctx, owner, viewer, domain.PrivacyKeyNoPaidMessages); err != nil || allowed {
		t.Fatalf("before import allowed=%v err=%v, want false/nil", allowed, err)
	}
	token, _, err := service.ExportNoPaidMessagesToken(ctx, owner, false, false, now)
	if err != nil {
		t.Fatalf("export token: %v", err)
	}
	if err := service.ImportNoPaidMessagesToken(ctx, owner, viewer, token, now); err != nil {
		t.Fatalf("import token: %v", err)
	}
	if allowed, err := service.CanSee(ctx, owner, viewer, domain.PrivacyKeyNoPaidMessages); err != nil || !allowed {
		t.Fatalf("after import allowed=%v err=%v, want true/nil", allowed, err)
	}
	rules, err := service.GetRules(ctx, owner, domain.PrivacyKeyNoPaidMessages)
	if err != nil {
		t.Fatalf("get rules: %v", err)
	}
	for _, rule := range rules.Rules {
		if rule.Kind == domain.PrivacyRuleDisallowUsers {
			for _, id := range rule.UserIDs {
				if id == viewer {
					t.Fatalf("rules = %+v, disallow_users still contains imported viewer", rules.Rules)
				}
			}
		}
	}
}
