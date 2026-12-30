package store

import (
	"context"

	"telesrv/internal/domain"
)

// SIMBindChallengeMatch selects which challenge secret ConsumeSIMBindChallenge
// matches on.
type SIMBindChallengeMatch string

const (
	// SIMBindMatchPhoneCodeHash matches the incoming requestSimBind challenge.
	SIMBindMatchPhoneCodeHash SIMBindChallengeMatch = "phone_code_hash"
	// SIMBindMatchToken matches the outbound challenge.
	SIMBindMatchToken SIMBindChallengeMatch = "token"
	// SIMBindMatchNonce matches the Layer 239 native challenge nonce.
	SIMBindMatchNonce SIMBindChallengeMatch = "nonce"
)

// SIMBindChallengeKind partitions the single per-user challenge by flow, so an
// incoming-code request and an outbound-token request do not invalidate each
// other.
type SIMBindChallengeKind string

const (
	SIMBindChallengeKindCode   SIMBindChallengeKind = "code"
	SIMBindChallengeKindToken  SIMBindChallengeKind = "token"
	SIMBindChallengeKindNative SIMBindChallengeKind = "native"
)

// Kind returns the challenge partition the match refers to.
func (m SIMBindChallengeMatch) Kind() SIMBindChallengeKind {
	switch m {
	case SIMBindMatchToken:
		return SIMBindChallengeKindToken
	case SIMBindMatchNonce:
		return SIMBindChallengeKindNative
	default:
		return SIMBindChallengeKindCode
	}
}

// KindOfChallenge derives the partition of a challenge from its explicit Kind
// or, for older rows, from its secret shape.
func KindOfChallenge(challenge domain.SIMBindChallenge) SIMBindChallengeKind {
	if challenge.Kind != "" {
		return SIMBindChallengeKind(challenge.Kind)
	}
	if challenge.Token != "" {
		return SIMBindChallengeKindToken
	}
	return SIMBindChallengeKindCode
}

// SIMBindStore persists the Layer 237 account SIM-bind state and the in-flight
// challenge. It stores only per-account bookkeeping; there is no telephony
// backend in this deployment.
type SIMBindStore interface {
	// GetSIMBindState loads the account's SIM-bind state. found=false means the
	// account has never bound a SIM and the defaults apply.
	GetSIMBindState(ctx context.Context, userID int64) (domain.SIMBindState, bool, error)
	// SetSIMBindState upserts the account's SIM-bind state.
	SetSIMBindState(ctx context.Context, state domain.SIMBindState) error

	// GetSIMBindChallenge loads the account's in-flight challenge for the given
	// flow (code or token).
	GetSIMBindChallenge(ctx context.Context, userID int64, match SIMBindChallengeMatch) (domain.SIMBindChallenge, bool, error)
	// SetSIMBindChallenge upserts the account's in-flight challenge for the flow
	// implied by the challenge's secret.
	SetSIMBindChallenge(ctx context.Context, challenge domain.SIMBindChallenge) error
	// IncrementSIMBindChallengeAttempts atomically increments the failed-attempt
	// counter of the challenge identified by the given field/value. found=false
	// means no matching challenge (a stale or foreign confirm must not burn the
	// current challenge's attempts).
	IncrementSIMBindChallengeAttempts(ctx context.Context, userID int64, match SIMBindChallengeMatch, value string) (int, bool, error)
	// ConsumeSIMBindChallenge atomically deletes and returns the challenge
	// identified by the given field/value, so only the confirm that read that
	// exact challenge can win and a concurrently reissued challenge is not
	// consumed. found=false means no matching challenge.
	ConsumeSIMBindChallenge(ctx context.Context, userID int64, match SIMBindChallengeMatch, value string) (domain.SIMBindChallenge, bool, error)
	// DeleteSIMBindChallenge clears the challenge identified by the given
	// field/value (identity-matched, so it cannot delete a reissued challenge).
	DeleteSIMBindChallenge(ctx context.Context, userID int64, match SIMBindChallengeMatch, value string) error
	// RestoreSIMBindChallenge re-inserts a consumed challenge only if no challenge
	// of that kind exists, so restoring after a failed bind cannot overwrite a
	// concurrently reissued challenge (ON CONFLICT DO NOTHING semantics).
	RestoreSIMBindChallenge(ctx context.Context, challenge domain.SIMBindChallenge) error

	// MarkSIMBindWeak atomically weakens a bound state (weak = weak OR bound)
	// without touching Bound/Primary/PrimaryAuthKey, so a client-reported SIM
	// change cannot clobber a concurrent bind.
	MarkSIMBindWeak(ctx context.Context, userID int64) error

	// MarkSIMBindBound atomically sets the bind fields, clears Weak (a verified
	// bind re-establishes trust after a reported SIM change), and leaves
	// Required/Restricted/UntilDate untouched. primary_auth_key is only
	// (re)assigned when primary is true, so a non-primary confirm cannot steal the
	// sim_bind_primary projection from the session that performed the primary bind.
	MarkSIMBindBound(ctx context.Context, userID int64, primary bool, primaryAuthKey string) error

	// UpdateSIMBindStatus updates only the Layer 239 status projection fields
	// (limited, prompt, next_check, last_seq) without touching the bind flags.
	UpdateSIMBindStatus(ctx context.Context, userID int64, limited bool, prompt string, nextCheck int, lastSeq int64) error
}
