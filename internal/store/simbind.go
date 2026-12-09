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
	// DeleteSIMBindChallenge clears the account's in-flight challenge.
	DeleteSIMBindChallenge(ctx context.Context, userID int64) error
}
