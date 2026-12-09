package store

import (
	"context"

	"telesrv/internal/domain"
)

// SIMBindStore persists the Layer 237 account SIM-bind state and the in-flight
// challenge. It stores only per-account bookkeeping; there is no telephony
// backend in this deployment.
type SIMBindStore interface {
	// GetSIMBindState loads the account's SIM-bind state. found=false means the
	// account has never bound a SIM and the defaults apply.
	GetSIMBindState(ctx context.Context, userID int64) (domain.SIMBindState, bool, error)
	// SetSIMBindState upserts the account's SIM-bind state.
	SetSIMBindState(ctx context.Context, state domain.SIMBindState) error

	// GetSIMBindChallenge loads the account's in-flight challenge.
	GetSIMBindChallenge(ctx context.Context, userID int64) (domain.SIMBindChallenge, bool, error)
	// SetSIMBindChallenge upserts the account's in-flight challenge.
	SetSIMBindChallenge(ctx context.Context, challenge domain.SIMBindChallenge) error
	// IncrementSIMBindChallengeAttempts atomically increments the challenge's
	// failed-attempt counter and returns the new value. found=false means the
	// challenge is gone.
	IncrementSIMBindChallengeAttempts(ctx context.Context, userID int64) (int, bool, error)
	// ConsumeSIMBindChallenge atomically deletes and returns the challenge, so
	// only one concurrent confirm can win it. found=false means it is gone.
	ConsumeSIMBindChallenge(ctx context.Context, userID int64) (domain.SIMBindChallenge, bool, error)
	// DeleteSIMBindChallenge clears the account's in-flight challenge.
	DeleteSIMBindChallenge(ctx context.Context, userID int64) error

	// MarkSIMBindWeak atomically weakens a bound state (weak = weak OR bound)
	// without touching Bound/Primary/PrimaryAuthKey, so a client-reported SIM
	// change cannot clobber a concurrent bind.
	MarkSIMBindWeak(ctx context.Context, userID int64) error

	// MarkSIMBindBound atomically sets the bind fields (bound, primary and the
	// binding auth key) without touching Weak/Required/Restricted/UntilDate, so a
	// concurrent MarkSIMBindWeak is preserved.
	MarkSIMBindBound(ctx context.Context, userID int64, primary bool, primaryAuthKey string) error
}
