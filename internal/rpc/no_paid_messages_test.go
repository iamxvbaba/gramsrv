package rpc

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/iamxvbaba/td/tg"
	"go.uber.org/zap/zaptest"

	appprivacy "telesrv/internal/app/privacy"
	appusers "telesrv/internal/app/users"
	"telesrv/internal/domain"
	"telesrv/internal/store/memory"
)

func newNoPaidMessagesRouter(t *testing.T) (*Router, *appprivacy.Service, domain.User, domain.User, domain.User) {
	t.Helper()
	ctx := context.Background()
	usersStore := memory.NewUserStore()
	owner, err := usersStore.Create(ctx, domain.User{AccessHash: 411, Phone: "15550004101", FirstName: "Owner"})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	sender, err := usersStore.Create(ctx, domain.User{AccessHash: 412, Phone: "15550004102", FirstName: "Sender"})
	if err != nil {
		t.Fatalf("create sender: %v", err)
	}
	other, err := usersStore.Create(ctx, domain.User{AccessHash: 413, Phone: "15550004103", FirstName: "Other"})
	if err != nil {
		t.Fatalf("create other: %v", err)
	}
	privacy := appprivacy.NewService(memory.NewPrivacyStore(), memory.NewContactStore())
	router := New(Config{PublicBaseURL: "https://example.test"}, Deps{
		Users:   appusers.NewService(usersStore),
		Privacy: privacy,
	}, zaptest.NewLogger(t), fixedClock{now: time.Unix(1_700_000_000, 0)})
	return router, privacy, owner, sender, other
}

func TestAccountToggleNoPaidMessagesExceptionAddsAllowUser(t *testing.T) {
	ctx := context.Background()
	router, privacy, owner, sender, _ := newNoPaidMessagesRouter(t)
	ctxOwner := WithUserID(ctx, owner.ID)

	ok, err := router.onAccountToggleNoPaidMessagesException(ctxOwner, &tg.AccountToggleNoPaidMessagesExceptionRequest{
		UserID: &tg.InputUser{UserID: sender.ID, AccessHash: sender.AccessHash},
	})
	if err != nil || !ok {
		t.Fatalf("toggle exception ok=%v err=%v, want true/nil", ok, err)
	}
	rules, err := privacy.GetRules(ctx, owner.ID, domain.PrivacyKeyNoPaidMessages)
	if err != nil {
		t.Fatalf("get rules: %v", err)
	}
	foundAllow := false
	for _, rule := range rules.Rules {
		if rule.Kind == domain.PrivacyRuleAllowUsers && len(rule.UserIDs) == 1 && rule.UserIDs[0] == sender.ID {
			foundAllow = true
		}
	}
	if !foundAllow {
		t.Fatalf("rules = %+v, want allow_users sender", rules.Rules)
	}
	if allowed, err := privacy.CanSee(ctx, owner.ID, sender.ID, domain.PrivacyKeyNoPaidMessages); err != nil || !allowed {
		t.Fatalf("CanSee = %v/%v, want true/nil", allowed, err)
	}
	// Toggling the same target again removes the exemption.
	ok, err = router.onAccountToggleNoPaidMessagesException(ctxOwner, &tg.AccountToggleNoPaidMessagesExceptionRequest{
		UserID: &tg.InputUser{UserID: sender.ID, AccessHash: sender.AccessHash},
	})
	if err != nil || !ok {
		t.Fatalf("second toggle ok=%v err=%v, want true/nil", ok, err)
	}
	if allowed, err := privacy.CanSee(ctx, owner.ID, sender.ID, domain.PrivacyKeyNoPaidMessages); err != nil || allowed {
		t.Fatalf("CanSee after remove = %v/%v, want false/nil", allowed, err)
	}
	parentReq := &tg.AccountToggleNoPaidMessagesExceptionRequest{
		UserID: &tg.InputUser{UserID: sender.ID, AccessHash: sender.AccessHash},
	}
	parentReq.SetParentPeer(&tg.InputPeerChannel{ChannelID: 12345, AccessHash: 1})
	if _, err := router.onAccountToggleNoPaidMessagesException(ctxOwner, parentReq); err == nil || !strings.Contains(err.Error(), "UNSUPPORTED") {
		t.Fatalf("parent_peer err = %v, want UNSUPPORTED", err)
	}
	if _, err := router.onAccountToggleNoPaidMessagesException(ctxOwner, &tg.AccountToggleNoPaidMessagesExceptionRequest{
		UserID:         &tg.InputUser{UserID: sender.ID, AccessHash: sender.AccessHash},
		RequirePayment: true,
	}); err == nil || !strings.Contains(err.Error(), "UNSUPPORTED") {
		t.Fatalf("require_payment err = %v, want UNSUPPORTED", err)
	}
	if _, err := router.onAccountToggleNoPaidMessagesException(ctxOwner, &tg.AccountToggleNoPaidMessagesExceptionRequest{
		UserID:        &tg.InputUser{UserID: sender.ID, AccessHash: sender.AccessHash},
		RefundCharged: true,
	}); err == nil || !strings.Contains(err.Error(), "UNSUPPORTED") {
		t.Fatalf("refund_charged err = %v, want UNSUPPORTED", err)
	}
	if _, err := router.onAccountToggleNoPaidMessagesException(ctxOwner, &tg.AccountToggleNoPaidMessagesExceptionRequest{
		UserID: &tg.InputUserSelf{},
	}); err == nil || !strings.Contains(err.Error(), "USER_ID_INVALID") {
		t.Fatalf("self exception err = %v, want USER_ID_INVALID", err)
	}
}

func TestContactsNoPaidMessagesTokenExportImportAndRevoke(t *testing.T) {
	ctx := context.Background()
	router, privacy, owner, sender, other := newNoPaidMessagesRouter(t)
	ctxOwner := WithUserID(ctx, owner.ID)
	ctxSender := WithUserID(ctx, sender.ID)
	ctxOther := WithUserID(ctx, other.ID)

	exported, err := router.onContactsExportNoPaidMessagesToken(ctxOwner, &tg.ContactsExportNoPaidMessagesTokenRequest{})
	if err != nil {
		t.Fatalf("export token: %v", err)
	}
	if exported.Token == "" || !strings.Contains(exported.URL, exported.Token) {
		t.Fatalf("exported token = %+v, want token and URL", exported)
	}
	if _, ok := exported.GetExpires(); ok {
		t.Fatalf("permanent token unexpectedly has expires: %+v", exported)
	}
	ownerInput := &tg.InputUser{UserID: owner.ID, AccessHash: owner.AccessHash}
	userClass, err := router.onContactsImportNoPaidMessagesToken(ctxSender, &tg.ContactsImportNoPaidMessagesTokenRequest{
		UserID: ownerInput,
		Token:  exported.Token,
	})
	if err != nil {
		t.Fatalf("import token: %v", err)
	}
	imported, ok := userClass.(*tg.User)
	if !ok || imported.ID != owner.ID {
		t.Fatalf("import returned %T/%+v, want owner user", userClass, userClass)
	}
	if allowed, err := privacy.CanSee(ctx, owner.ID, sender.ID, domain.PrivacyKeyNoPaidMessages); err != nil || !allowed {
		t.Fatalf("imported token allowance = %v/%v, want true/nil", allowed, err)
	}
	if _, err := router.onContactsImportNoPaidMessagesToken(ctxOther, &tg.ContactsImportNoPaidMessagesTokenRequest{
		UserID: ownerInput,
		Token:  "npm1_not-a-real-token",
	}); err == nil || !strings.Contains(err.Error(), "USER_TOKEN_INVALID") {
		t.Fatalf("invalid import err = %v, want USER_TOKEN_INVALID", err)
	}

	replacement, err := router.onContactsExportNoPaidMessagesToken(ctxOwner, &tg.ContactsExportNoPaidMessagesTokenRequest{
		Revoke:    true,
		Temporary: true,
	})
	if err != nil {
		t.Fatalf("export replacement token: %v", err)
	}
	if _, ok := replacement.GetExpires(); !ok {
		t.Fatalf("temporary token missing expires: %+v", replacement)
	}
	if _, err := router.onContactsImportNoPaidMessagesToken(ctxOther, &tg.ContactsImportNoPaidMessagesTokenRequest{
		UserID: ownerInput,
		Token:  exported.Token,
	}); err == nil || !strings.Contains(err.Error(), "USER_TOKEN_INVALID") {
		t.Fatalf("revoked old import err = %v, want USER_TOKEN_INVALID", err)
	}
	if _, err := router.onContactsImportNoPaidMessagesToken(ctxOther, &tg.ContactsImportNoPaidMessagesTokenRequest{
		UserID: ownerInput,
		Token:  replacement.Token,
	}); err != nil {
		t.Fatalf("replacement import: %v", err)
	}
}
