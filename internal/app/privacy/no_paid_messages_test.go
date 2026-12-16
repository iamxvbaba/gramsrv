package privacy

import (
	"context"
	"errors"
	"testing"

	"telesrv/internal/domain"
	"telesrv/internal/store/memory"
)

func TestNoPaidMessagesTokenExportImportRevokeAndExpiry(t *testing.T) {
	ctx := context.Background()
	store := memory.NewPrivacyStore()
	service := NewService(store, memory.NewContactStore())
	const owner, viewer, other = int64(101), int64(202), int64(303)
	now := 1_700_000_000

	token, expires, err := service.ExportNoPaidMessagesToken(ctx, owner, false, false, now)
	if err != nil {
		t.Fatalf("export permanent token: %v", err)
	}
	if token == "" || expires != 0 {
		t.Fatalf("export permanent token = %q expires=%d, want token and no expiry", token, expires)
	}
	if allowed, err := service.CanSee(ctx, owner, viewer, domain.PrivacyKeyNoPaidMessages); err != nil || allowed {
		t.Fatalf("before import allowed=%v err=%v, want false/nil", allowed, err)
	}
	if err := service.ImportNoPaidMessagesToken(ctx, owner, viewer, token, now); err != nil {
		t.Fatalf("import permanent token: %v", err)
	}
	if allowed, err := service.CanSee(ctx, owner, viewer, domain.PrivacyKeyNoPaidMessages); err != nil || !allowed {
		t.Fatalf("after import allowed=%v err=%v, want true/nil", allowed, err)
	}
	if err := service.ImportNoPaidMessagesToken(ctx, owner, owner, token, now); !errors.Is(err, domain.ErrNoPaidMessagesTokenInvalid) {
		t.Fatalf("self import err=%v, want ErrNoPaidMessagesTokenInvalid", err)
	}
	if err := service.ImportNoPaidMessagesToken(ctx, owner, other, "npm1_bad", now); !errors.Is(err, domain.ErrNoPaidMessagesTokenInvalid) {
		t.Fatalf("invalid token err=%v, want ErrNoPaidMessagesTokenInvalid", err)
	}

	revokedOld, _, err := service.ExportNoPaidMessagesToken(ctx, owner, false, false, now+1)
	if err != nil {
		t.Fatalf("export old token: %v", err)
	}
	revokedNew, _, err := service.ExportNoPaidMessagesToken(ctx, owner, false, true, now+2)
	if err != nil {
		t.Fatalf("export replacement token with revoke: %v", err)
	}
	if err := service.ImportNoPaidMessagesToken(ctx, owner, other, revokedOld, now+3); !errors.Is(err, domain.ErrNoPaidMessagesTokenInvalid) {
		t.Fatalf("revoked token import err=%v, want ErrNoPaidMessagesTokenInvalid", err)
	}
	if err := service.ImportNoPaidMessagesToken(ctx, owner, other, revokedNew, now+3); err != nil {
		t.Fatalf("replacement token import: %v", err)
	}

	temporary, expires, err := service.ExportNoPaidMessagesToken(ctx, owner, true, false, now)
	if err != nil {
		t.Fatalf("export temporary token: %v", err)
	}
	if temporary == "" || temporary == token || expires != now+domain.NoPaidMessagesTokenTemporaryTTLSeconds {
		t.Fatalf("export temporary token = %q expires=%d, want distinct token expiring at TTL", temporary, expires)
	}
	if err := service.ImportNoPaidMessagesToken(ctx, owner, viewer, temporary, expires); !errors.Is(err, domain.ErrNoPaidMessagesTokenInvalid) {
		t.Fatalf("expired temporary import err=%v, want ErrNoPaidMessagesTokenInvalid", err)
	}
	if err := service.ImportNoPaidMessagesToken(ctx, owner, viewer, temporary, expires-1); err != nil {
		t.Fatalf("unexpired temporary import: %v", err)
	}
}
