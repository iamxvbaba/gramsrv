package memory

import (
	"context"
	"testing"
	"time"

	"telesrv/internal/domain"
	"telesrv/internal/store"
)

func TestAuthorizationSettingsAndTTLPersist(t *testing.T) {
	ctx := context.Background()
	keys := NewAuthKeyStore()
	auths := NewAuthorizationStore()
	keyID := [8]byte{0x44}
	if err := keys.Save(ctx, store.AuthKeyData{ID: keyID}); err != nil {
		t.Fatalf("save auth key: %v", err)
	}
	if err := auths.Bind(ctx, domain.Authorization{
		AuthKeyID: keyID, UserID: 42, Hash: 4242, Unconfirmed: true,
	}); err != nil {
		t.Fatalf("bind authorization: %v", err)
	}
	confirmed := true
	encryptedDisabled := true
	callsDisabled := true
	updated, found, err := auths.UpdateAuthorizationSettings(ctx, 42, 4242, domain.AuthorizationSettingsUpdate{
		Confirmed:                 &confirmed,
		EncryptedRequestsDisabled: &encryptedDisabled,
		CallRequestsDisabled:      &callsDisabled,
	})
	if err != nil || !found {
		t.Fatalf("update settings = %+v found=%v err=%v", updated, found, err)
	}
	if updated.Unconfirmed || !updated.EncryptedRequestsDisabled || !updated.CallRequestsDisabled {
		t.Fatalf("updated settings = %+v", updated)
	}
	ttl, found, err := auths.SetAuthorizationTTL(ctx, keyID, 7)
	if err != nil || !found || ttl.SessionTTLDays != 7 {
		t.Fatalf("set ttl = %+v found=%v err=%v", ttl, found, err)
	}
	got, found, err := auths.ByAuthKey(ctx, keyID)
	if err != nil || !found || got.SessionTTLDays != 7 || !got.EncryptedRequestsDisabled || !got.CallRequestsDisabled || got.Unconfirmed {
		t.Fatalf("round trip authorization = %+v found=%v err=%v", got, found, err)
	}

	now := time.Now()
	expired := domain.Authorization{CreatedAt: now.Add(-2 * 24 * time.Hour), SessionTTLDays: 1}
	if !expired.ExpiredAt(now, 180) {
		t.Fatal("session TTL override 1 day did not expire after 2 days")
	}
	accountDefault := domain.Authorization{CreatedAt: now.Add(-2 * 24 * time.Hour)}
	if accountDefault.ExpiredAt(now, 180) {
		t.Fatal("default 180-day account TTL expired after 2 days")
	}
	if !accountDefault.ExpiredAt(now, 1) {
		t.Fatal("account default 1-day TTL did not expire after 2 days")
	}
}
