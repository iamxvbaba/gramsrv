package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/jackc/pgx/v5"

	"telesrv/internal/domain"
	"telesrv/internal/store"
	"telesrv/internal/store/postgres/sqlcgen"
)

var (
	_ store.PrivacyStore             = (*PrivacyStore)(nil)
	_ store.NoPaidMessagesTokenStore = (*PrivacyStore)(nil)
)

// PrivacyStore persists account privacy rules in PostgreSQL.
type PrivacyStore struct {
	db sqlcgen.DBTX
}

func NewPrivacyStore(db sqlcgen.DBTX) *PrivacyStore {
	return &PrivacyStore{db: db}
}

func (s *PrivacyStore) GetPrivacyRules(ctx context.Context, ownerUserID int64, key domain.PrivacyKey) (domain.PrivacyRules, bool, error) {
	row := s.db.QueryRow(ctx, `
SELECT rules::text
FROM account_privacy_rules
WHERE owner_user_id = $1
  AND privacy_key = $2
`, ownerUserID, string(key))
	var raw string
	if err := row.Scan(&raw); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.PrivacyRules{}, false, nil
		}
		return domain.PrivacyRules{}, false, fmt.Errorf("get privacy rules: %w", err)
	}
	rules, err := decodePrivacyRulesJSON(raw)
	if err != nil {
		return domain.PrivacyRules{}, false, err
	}
	return domain.PrivacyRules{OwnerUserID: ownerUserID, Key: key, Rules: rules}, true, nil
}

func (s *PrivacyStore) SetPrivacyRules(ctx context.Context, rules domain.PrivacyRules) error {
	return setPrivacyRules(ctx, s.db, rules)
}

func setPrivacyRules(ctx context.Context, db sqlcgen.DBTX, rules domain.PrivacyRules) error {
	raw, err := json.Marshal(rules.Rules)
	if err != nil {
		return err
	}
	_, err = db.Exec(ctx, `
INSERT INTO account_privacy_rules (owner_user_id, privacy_key, rules, updated_at)
VALUES ($1, $2, $3::jsonb, NOW())
ON CONFLICT (owner_user_id, privacy_key) DO UPDATE SET
  rules = EXCLUDED.rules,
  updated_at = EXCLUDED.updated_at
`, rules.OwnerUserID, string(rules.Key), string(raw))
	if err != nil {
		return fmt.Errorf("set privacy rules: %w", err)
	}
	return nil
}

func (s *PrivacyStore) MutatePrivacyRules(
	ctx context.Context,
	ownerUserID int64,
	key domain.PrivacyKey,
	mutate func(domain.PrivacyRules) (domain.PrivacyRules, bool, error),
) (domain.PrivacyRules, bool, error) {
	var (
		out     domain.PrivacyRules
		changed bool
	)
	err := withTx(ctx, s.db, "mutate privacy rules", func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
			"privacy-rules:"+strconv.FormatInt(ownerUserID, 10)+":"+string(key)); err != nil {
			return fmt.Errorf("lock privacy rules: %w", err)
		}
		current := domain.PrivacyRules{OwnerUserID: ownerUserID, Key: key}
		row := tx.QueryRow(ctx, `
SELECT rules::text
FROM account_privacy_rules
WHERE owner_user_id = $1
  AND privacy_key = $2`, ownerUserID, string(key))
		var raw string
		if err := row.Scan(&raw); err != nil {
			if !errors.Is(err, pgx.ErrNoRows) {
				return fmt.Errorf("load privacy rules for mutation: %w", err)
			}
		} else {
			decoded, err := decodePrivacyRulesJSON(raw)
			if err != nil {
				return err
			}
			current.Rules = decoded
		}
		next, didChange, err := mutate(current)
		if err != nil {
			return err
		}
		next.OwnerUserID = ownerUserID
		next.Key = key
		if didChange {
			if err := setPrivacyRules(ctx, tx, next); err != nil {
				return err
			}
		}
		out = next
		changed = didChange
		return nil
	})
	if err != nil {
		return domain.PrivacyRules{}, false, err
	}
	return out, changed, nil
}

func (s *PrivacyStore) ListPrivacyRules(ctx context.Context, ownerUserIDs []int64, keys []domain.PrivacyKey) ([]domain.PrivacyRules, error) {
	if len(ownerUserIDs) == 0 || len(keys) == 0 {
		return nil, nil
	}
	rows, err := s.db.Query(ctx, `
SELECT owner_user_id, privacy_key, rules::text
FROM account_privacy_rules
WHERE owner_user_id = ANY($1::bigint[])
  AND privacy_key = ANY($2::text[])
`, ownerUserIDs, privacyKeyStrings(keys))
	if err != nil {
		return nil, fmt.Errorf("list privacy rules: %w", err)
	}
	defer rows.Close()
	out := make([]domain.PrivacyRules, 0)
	for rows.Next() {
		var ownerUserID int64
		var key string
		var raw string
		if err := rows.Scan(&ownerUserID, &key, &raw); err != nil {
			return nil, err
		}
		rules, err := decodePrivacyRulesJSON(raw)
		if err != nil {
			return nil, err
		}
		out = append(out, domain.PrivacyRules{
			OwnerUserID: ownerUserID,
			Key:         domain.PrivacyKey(key),
			Rules:       rules,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *PrivacyStore) SaveNoPaidMessagesToken(ctx context.Context, token domain.NoPaidMessagesToken, revokeExisting bool) error {
	if token.OwnerUserID == 0 {
		return domain.ErrNoPaidMessagesTokenInvalid
	}
	return withTx(ctx, s.db, "save no paid messages token", func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
			"no-paid-messages-tokens:"+strconv.FormatInt(token.OwnerUserID, 10)); err != nil {
			return fmt.Errorf("lock no paid messages tokens: %w", err)
		}
		if revokeExisting {
			if _, err := tx.Exec(ctx, `
UPDATE no_paid_messages_tokens
SET revoked = true
WHERE owner_user_id = $1 AND NOT revoked`, token.OwnerUserID); err != nil {
				return fmt.Errorf("revoke no paid messages tokens: %w", err)
			}
		}
		if _, err := tx.Exec(ctx, `
INSERT INTO no_paid_messages_tokens (
    owner_user_id, token_hash, expires, temporary, revoked, created_at
)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (owner_user_id, token_hash) DO UPDATE SET
    expires = EXCLUDED.expires,
    temporary = EXCLUDED.temporary,
    revoked = EXCLUDED.revoked,
    created_at = EXCLUDED.created_at`,
			token.OwnerUserID, token.TokenHash[:], token.Expires, token.Temporary, token.Revoked, token.CreatedAt); err != nil {
			return fmt.Errorf("save no paid messages token: %w", err)
		}
		if _, err := tx.Exec(ctx, `
DELETE FROM no_paid_messages_tokens
WHERE owner_user_id = $1
  AND token_hash IN (
    SELECT token_hash FROM no_paid_messages_tokens
    WHERE owner_user_id = $1
    ORDER BY created_at DESC, token_hash DESC
    OFFSET $2
  )`, token.OwnerUserID, domain.MaxNoPaidMessagesTokensPerOwner); err != nil {
			return fmt.Errorf("prune no paid messages tokens: %w", err)
		}
		return nil
	})
}

func (s *PrivacyStore) GetNoPaidMessagesToken(ctx context.Context, ownerUserID int64, tokenHash [32]byte) (domain.NoPaidMessagesToken, bool, error) {
	row := s.db.QueryRow(ctx, `
SELECT owner_user_id, token_hash, expires, temporary, revoked, created_at
FROM no_paid_messages_tokens
WHERE owner_user_id = $1 AND token_hash = $2`, ownerUserID, tokenHash[:])
	var token domain.NoPaidMessagesToken
	var rawHash []byte
	if err := row.Scan(&token.OwnerUserID, &rawHash, &token.Expires, &token.Temporary, &token.Revoked, &token.CreatedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.NoPaidMessagesToken{}, false, nil
		}
		return domain.NoPaidMessagesToken{}, false, fmt.Errorf("get no paid messages token: %w", err)
	}
	if len(rawHash) != len(token.TokenHash) {
		return domain.NoPaidMessagesToken{}, false, fmt.Errorf("get no paid messages token: invalid hash length %d", len(rawHash))
	}
	copy(token.TokenHash[:], rawHash)
	return token, true, nil
}

func (s *PrivacyStore) RevokeNoPaidMessagesTokens(ctx context.Context, ownerUserID int64) error {
	if _, err := s.db.Exec(ctx, `
UPDATE no_paid_messages_tokens
SET revoked = true
WHERE owner_user_id = $1 AND NOT revoked`, ownerUserID); err != nil {
		return fmt.Errorf("revoke no paid messages tokens: %w", err)
	}
	return nil
}

func privacyKeyStrings(keys []domain.PrivacyKey) []string {
	out := make([]string, 0, len(keys))
	for _, key := range keys {
		out = append(out, string(key))
	}
	return out
}

func decodePrivacyRulesJSON(raw string) ([]domain.PrivacyRule, error) {
	if raw == "" {
		return nil, nil
	}
	var rules []domain.PrivacyRule
	if err := json.Unmarshal([]byte(raw), &rules); err != nil {
		return nil, fmt.Errorf("decode privacy rules: %w", err)
	}
	for i := range rules {
		rules[i].UserIDs = append([]int64(nil), rules[i].UserIDs...)
		rules[i].ChatIDs = append([]int64(nil), rules[i].ChatIDs...)
	}
	return rules, nil
}
