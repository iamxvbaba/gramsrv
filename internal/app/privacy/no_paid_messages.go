package privacy

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"strings"

	"telesrv/internal/domain"
	"telesrv/internal/store"
)

const noPaidMessagesTokenPrefix = "npm1_"

// ExportNoPaidMessagesToken creates a fresh exemption token owned by
// ownerUserID. When revoke is true all previously issued tokens for the owner
// are revoked first. Temporary tokens expire after
// domain.NoPaidMessagesTokenTemporaryTTLSeconds.
func (s *Service) ExportNoPaidMessagesToken(
	ctx context.Context,
	ownerUserID int64,
	temporary, revoke bool,
	now int,
) (string, int, error) {
	if s == nil || ownerUserID == 0 {
		return "", 0, domain.ErrPrivacyKeyInvalid
	}
	tokens, ok := s.rules.(store.NoPaidMessagesTokenStore)
	if !ok || tokens == nil {
		return "", 0, domain.ErrNoPaidMessagesTokenUnavailable
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", 0, err
	}
	token := noPaidMessagesTokenPrefix + base64.RawURLEncoding.EncodeToString(raw)
	hash := sha256.Sum256([]byte(token))
	expires := 0
	if temporary {
		expires = now + domain.NoPaidMessagesTokenTemporaryTTLSeconds
	}
	if revoke {
		if err := tokens.RevokeNoPaidMessagesTokens(ctx, ownerUserID); err != nil {
			return "", 0, err
		}
	}
	if err := tokens.SaveNoPaidMessagesToken(ctx, domain.NoPaidMessagesToken{
		OwnerUserID: ownerUserID,
		TokenHash:   hash,
		Expires:     expires,
		Temporary:   temporary,
		CreatedAt:   now,
	}); err != nil {
		return "", 0, err
	}
	return token, expires, nil
}

// ImportNoPaidMessagesToken validates ownerUserID's token and adds viewerUserID
// to the owner's PrivacyKeyNoPaidMessages allow-list. The plaintext token is
// never stored; only its SHA-256 digest is looked up.
func (s *Service) ImportNoPaidMessagesToken(
	ctx context.Context,
	ownerUserID, viewerUserID int64,
	token string,
	now int,
) error {
	trimmed := strings.TrimSpace(token)
	if ownerUserID == 0 || viewerUserID == 0 || ownerUserID == viewerUserID ||
		trimmed == "" || len(trimmed) > domain.MaxNoPaidMessagesTokenLength ||
		!strings.HasPrefix(trimmed, noPaidMessagesTokenPrefix) {
		return domain.ErrNoPaidMessagesTokenInvalid
	}
	tokens, ok := s.rules.(store.NoPaidMessagesTokenStore)
	if !ok || tokens == nil {
		return domain.ErrNoPaidMessagesTokenUnavailable
	}
	hash := sha256.Sum256([]byte(trimmed))
	record, found, err := tokens.GetNoPaidMessagesToken(ctx, ownerUserID, hash)
	if err != nil {
		return err
	}
	if !found || record.Revoked || (record.Expires > 0 && now >= record.Expires) {
		return domain.ErrNoPaidMessagesTokenInvalid
	}
	_, _, err = s.AddAllowUser(ctx, ownerUserID, domain.PrivacyKeyNoPaidMessages, viewerUserID)
	return err
}

// Forward token-store capabilities through the read-model cache wrapper so the
// production privacy service sees the same capabilities as the underlying store.
func (c *CachedPrivacyStore) SaveNoPaidMessagesToken(ctx context.Context, token domain.NoPaidMessagesToken) error {
	inner, ok := c.inner.(store.NoPaidMessagesTokenStore)
	if !ok {
		return domain.ErrNoPaidMessagesTokenUnavailable
	}
	return inner.SaveNoPaidMessagesToken(ctx, token)
}

func (c *CachedPrivacyStore) GetNoPaidMessagesToken(ctx context.Context, ownerUserID int64, tokenHash [32]byte) (domain.NoPaidMessagesToken, bool, error) {
	inner, ok := c.inner.(store.NoPaidMessagesTokenStore)
	if !ok {
		return domain.NoPaidMessagesToken{}, false, domain.ErrNoPaidMessagesTokenUnavailable
	}
	return inner.GetNoPaidMessagesToken(ctx, ownerUserID, tokenHash)
}

func (c *CachedPrivacyStore) RevokeNoPaidMessagesTokens(ctx context.Context, ownerUserID int64) error {
	inner, ok := c.inner.(store.NoPaidMessagesTokenStore)
	if !ok {
		return domain.ErrNoPaidMessagesTokenUnavailable
	}
	return inner.RevokeNoPaidMessagesTokens(ctx, ownerUserID)
}
