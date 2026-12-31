package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"telesrv/internal/domain"
	"telesrv/internal/store"
	"telesrv/internal/store/postgres/sqlcgen"
)

// SIMBindStore implements store.SIMBindStore on PostgreSQL.
type SIMBindStore struct {
	db sqlcgen.DBTX
}

var _ store.SIMBindStore = (*SIMBindStore)(nil)

func NewSIMBindStore(db sqlcgen.DBTX) *SIMBindStore {
	return &SIMBindStore{db: db}
}

func (s *SIMBindStore) GetSIMBindState(ctx context.Context, userID int64) (domain.SIMBindState, bool, error) {
	if s == nil || s.db == nil || userID == 0 {
		return domain.SIMBindState{}, false, domain.ErrSIMBindStateInvalid
	}
	var state domain.SIMBindState
	err := s.db.QueryRow(ctx, `SELECT user_id,bound,primary_sim,weak,required,restricted,until_date,primary_auth_key,limited,prompt,next_check,last_seq
FROM sim_bind_state WHERE user_id=$1`, userID).
		Scan(&state.UserID, &state.Bound, &state.Primary, &state.Weak, &state.Required, &state.Restricted, &state.UntilDate, &state.PrimaryAuthKey,
			&state.Limited, &state.Prompt, &state.NextCheck, &state.LastSeq)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.SIMBindState{}, false, nil
	}
	if err != nil {
		return domain.SIMBindState{}, false, fmt.Errorf("get sim bind state: %w", err)
	}
	return state, true, nil
}

func (s *SIMBindStore) SetSIMBindState(ctx context.Context, state domain.SIMBindState) error {
	if s == nil || s.db == nil || state.UserID == 0 {
		return domain.ErrSIMBindStateInvalid
	}
	_, err := s.db.Exec(ctx, `INSERT INTO sim_bind_state
(user_id,bound,primary_sim,weak,required,restricted,until_date,primary_auth_key,limited,prompt,next_check,last_seq,updated_at)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,now())
ON CONFLICT (user_id) DO UPDATE SET
bound=EXCLUDED.bound,
primary_sim=EXCLUDED.primary_sim,
weak=EXCLUDED.weak,
required=EXCLUDED.required,
restricted=EXCLUDED.restricted,
until_date=EXCLUDED.until_date,
primary_auth_key=EXCLUDED.primary_auth_key,
limited=EXCLUDED.limited,
prompt=EXCLUDED.prompt,
next_check=EXCLUDED.next_check,
last_seq=EXCLUDED.last_seq,
updated_at=now()`,
		state.UserID, state.Bound, state.Primary, state.Weak, state.Required, state.Restricted, state.UntilDate, state.PrimaryAuthKey,
		state.Limited, state.Prompt, state.NextCheck, state.LastSeq)
	if err != nil {
		return fmt.Errorf("set sim bind state: %w", err)
	}
	return nil
}

func (s *SIMBindStore) GetSIMBindChallenge(ctx context.Context, userID int64, match store.SIMBindChallengeMatch) (domain.SIMBindChallenge, bool, error) {
	if s == nil || s.db == nil || userID == 0 {
		return domain.SIMBindChallenge{}, false, domain.ErrSIMBindStateInvalid
	}
	var challenge domain.SIMBindChallenge
	var numbers []string
	err := s.db.QueryRow(ctx, `SELECT kind,user_id,token,phone_code_hash,expires,numbers,attempts
FROM sim_bind_challenge WHERE user_id=$1 AND kind=$2`, userID, string(match.Kind())).
		Scan(&challenge.Kind, &challenge.UserID, &challenge.Token, &challenge.PhoneCodeHash, &challenge.Expires, &numbers, &challenge.Attempts)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.SIMBindChallenge{}, false, nil
	}
	if err != nil {
		return domain.SIMBindChallenge{}, false, fmt.Errorf("get sim bind challenge: %w", err)
	}
	challenge.Numbers = append([]string(nil), numbers...)
	return challenge, true, nil
}
func (s *SIMBindStore) SetSIMBindChallenge(ctx context.Context, challenge domain.SIMBindChallenge) error {
	if s == nil || s.db == nil || challenge.UserID == 0 {
		return domain.ErrSIMBindStateInvalid
	}
	// numbers is text[] NOT NULL: a nil slice encodes as SQL NULL and the column
	// rejects it, so normalize to an empty array (the incoming request flow
	// leaves Numbers unset).
	numbers := challenge.Numbers
	if numbers == nil {
		numbers = []string{}
	}
	_, err := s.db.Exec(ctx, `INSERT INTO sim_bind_challenge
(user_id,kind,token,phone_code_hash,expires,numbers,attempts,updated_at)
VALUES($1,$2,$3,$4,$5,$6,$7,now())
ON CONFLICT (user_id,kind) DO UPDATE SET
token=EXCLUDED.token,
phone_code_hash=EXCLUDED.phone_code_hash,
expires=EXCLUDED.expires,
numbers=EXCLUDED.numbers,
attempts=EXCLUDED.attempts,
updated_at=now()`,
		challenge.UserID, string(store.KindOfChallenge(challenge)), challenge.Token, challenge.PhoneCodeHash, challenge.Expires, numbers, challenge.Attempts)
	if err != nil {
		return fmt.Errorf("set sim bind challenge: %w", err)
	}
	return nil
}

func (s *SIMBindStore) IncrementSIMBindChallengeAttempts(ctx context.Context, userID int64, match store.SIMBindChallengeMatch, value string) (int, bool, error) {
	if s == nil || s.db == nil || userID == 0 {
		return 0, false, domain.ErrSIMBindStateInvalid
	}
	var query string
	switch match {
	case store.SIMBindMatchPhoneCodeHash:
		query = `UPDATE sim_bind_challenge SET attempts = attempts + 1, updated_at = now()
WHERE user_id=$1 AND kind=$2 AND phone_code_hash=$3 RETURNING attempts`
	case store.SIMBindMatchToken, store.SIMBindMatchNonce:
		query = `UPDATE sim_bind_challenge SET attempts = attempts + 1, updated_at = now()
WHERE user_id=$1 AND kind=$2 AND token=$3 RETURNING attempts`
	default:
		return 0, false, nil
	}
	var attempts int
	err := s.db.QueryRow(ctx, query, userID, string(match.Kind()), value).Scan(&attempts)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("increment sim bind challenge attempts: %w", err)
	}
	return attempts, true, nil
}

func (s *SIMBindStore) ConsumeSIMBindChallenge(ctx context.Context, userID int64, match store.SIMBindChallengeMatch, value string) (domain.SIMBindChallenge, bool, error) {
	if s == nil || s.db == nil || userID == 0 {
		return domain.SIMBindChallenge{}, false, domain.ErrSIMBindStateInvalid
	}
	var query string
	switch match {
	case store.SIMBindMatchPhoneCodeHash:
		query = `DELETE FROM sim_bind_challenge WHERE user_id=$1 AND kind=$2 AND phone_code_hash=$3
RETURNING kind,user_id,token,phone_code_hash,expires,numbers,attempts`
	case store.SIMBindMatchToken, store.SIMBindMatchNonce:
		query = `DELETE FROM sim_bind_challenge WHERE user_id=$1 AND kind=$2 AND token=$3
RETURNING kind,user_id,token,phone_code_hash,expires,numbers,attempts`
	default:
		return domain.SIMBindChallenge{}, false, nil
	}
	var challenge domain.SIMBindChallenge
	var numbers []string
	err := s.db.QueryRow(ctx, query, userID, string(match.Kind()), value).
		Scan(&challenge.Kind, &challenge.UserID, &challenge.Token, &challenge.PhoneCodeHash, &challenge.Expires, &numbers, &challenge.Attempts)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.SIMBindChallenge{}, false, nil
	}
	if err != nil {
		return domain.SIMBindChallenge{}, false, fmt.Errorf("consume sim bind challenge: %w", err)
	}
	challenge.Numbers = append([]string(nil), numbers...)
	return challenge, true, nil
}

// MarkSIMBindWeak atomically sets weak on a bound state without touching
// Bound/Primary/PrimaryAuthKey, so a client-reported change cannot clobber a
// concurrent bind.
func (s *SIMBindStore) MarkSIMBindWeak(ctx context.Context, userID int64) error {
	if s == nil || s.db == nil || userID == 0 {
		return domain.ErrSIMBindStateInvalid
	}
	if _, err := s.db.Exec(ctx, `UPDATE sim_bind_state SET weak = true, updated_at = now()
WHERE user_id=$1 AND bound = true`, userID); err != nil {
		return fmt.Errorf("mark sim bind weak: %w", err)
	}
	return nil
}

// MarkSIMBindBound atomically sets the bind fields and clears weak (a verified
// bind re-establishes trust after a reported SIM change), preserving a concurrent
// required/restricted/until_date update. primary_auth_key is only (re)assigned
// when primary is true, so a non-primary confirm cannot steal the
// sim_bind_primary projection.
func (s *SIMBindStore) MarkSIMBindBound(ctx context.Context, userID int64, primary bool, primaryAuthKey string) error {
	if s == nil || s.db == nil || userID == 0 {
		return domain.ErrSIMBindStateInvalid
	}
	var authKeyArg *string
	if primary && primaryAuthKey != "" {
		authKeyArg = &primaryAuthKey
	}
	// Explicit casts: an untyped parameter in a NullTest/CASE condition cannot be
	// resolved by PostgreSQL (42P18), so $2/$3 are cast in every position.
	_, err := s.db.Exec(ctx, `INSERT INTO sim_bind_state (user_id,bound,weak,primary_sim,primary_auth_key,updated_at)
VALUES($1,true,false,$2::boolean,COALESCE($3::text,''),now())
ON CONFLICT (user_id) DO UPDATE SET
bound = true,
weak = false,
primary_sim = sim_bind_state.primary_sim OR EXCLUDED.primary_sim,
primary_auth_key = CASE WHEN $2::boolean AND $3::text IS NOT NULL THEN $3::text ELSE sim_bind_state.primary_auth_key END,
updated_at = now()`, userID, primary, authKeyArg)
	if err != nil {
		return fmt.Errorf("mark sim bind bound: %w", err)
	}
	return nil
}

func (s *SIMBindStore) UpdateSIMBindStatus(ctx context.Context, userID int64, limited bool, prompt string, nextCheck int, lastSeq int64) error {
	if s == nil || s.db == nil || userID == 0 {
		return domain.ErrSIMBindStateInvalid
	}
	if len(prompt) > 32 {
		return domain.ErrSIMBindStateInvalid
	}
	if _, err := s.db.Exec(ctx, `INSERT INTO sim_bind_state (user_id,limited,prompt,next_check,last_seq,updated_at)
VALUES($1,$2,$3,$4,$5,now())
ON CONFLICT (user_id) DO UPDATE SET
limited=EXCLUDED.limited,
prompt=EXCLUDED.prompt,
next_check=EXCLUDED.next_check,
last_seq=EXCLUDED.last_seq,
updated_at=now()`, userID, limited, prompt, nextCheck, lastSeq); err != nil {
		return fmt.Errorf("update sim bind status: %w", err)
	}
	return nil
}

func (s *SIMBindStore) DeleteSIMBindChallenge(ctx context.Context, userID int64, match store.SIMBindChallengeMatch, value string) error {
	if s == nil || s.db == nil || userID == 0 {
		return domain.ErrSIMBindStateInvalid
	}
	var query string
	switch match {
	case store.SIMBindMatchPhoneCodeHash:
		query = `DELETE FROM sim_bind_challenge WHERE user_id=$1 AND kind=$2 AND phone_code_hash=$3`
	case store.SIMBindMatchToken, store.SIMBindMatchNonce:
		query = `DELETE FROM sim_bind_challenge WHERE user_id=$1 AND kind=$2 AND token=$3`
	default:
		return nil
	}
	if _, err := s.db.Exec(ctx, query, userID, string(match.Kind()), value); err != nil {
		return fmt.Errorf("delete sim bind challenge: %w", err)
	}
	return nil
}

func (s *SIMBindStore) RestoreSIMBindChallenge(ctx context.Context, challenge domain.SIMBindChallenge) error {
	if s == nil || s.db == nil || challenge.UserID == 0 {
		return domain.ErrSIMBindStateInvalid
	}
	numbers := challenge.Numbers
	if numbers == nil {
		numbers = []string{}
	}
	_, err := s.db.Exec(ctx, `INSERT INTO sim_bind_challenge
(user_id,kind,token,phone_code_hash,expires,numbers,attempts,updated_at)
VALUES($1,$2,$3,$4,$5,$6,$7,now())
ON CONFLICT (user_id,kind) DO NOTHING`,
		challenge.UserID, string(store.KindOfChallenge(challenge)), challenge.Token, challenge.PhoneCodeHash, challenge.Expires, numbers, challenge.Attempts)
	if err != nil {
		return fmt.Errorf("restore sim bind challenge: %w", err)
	}
	return nil
}
