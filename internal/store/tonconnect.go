package store

import (
	"context"

	"telesrv/internal/domain"
)

// TonConnectStore persists TON Connect sessions and their request queues. The
// memory backend is the shipped implementation; sessions are short-lived, but
// the interface leaves room for a durable backend.
type TonConnectStore interface {
	// CreateSession commits a new session (with its caller-assigned random id)
	// and returns it.
	CreateSession(ctx context.Context, session domain.TonConnectSession) (domain.TonConnectSession, error)
	// Session returns one of the user's sessions by ID.
	Session(ctx context.Context, userID, sessionID int64) (domain.TonConnectSession, bool, error)
	// SessionByID returns a session by id without a user check. The id is the
	// unguessable bridge capability the dapp presents.
	SessionByID(ctx context.Context, sessionID int64) (domain.TonConnectSession, bool, error)
	// Sessions returns the user's sessions, newest first.
	Sessions(ctx context.Context, userID int64) ([]domain.TonConnectSession, error)
	// UpdateSession stores a mutated session.
	UpdateSession(ctx context.Context, session domain.TonConnectSession) error
	// NextEventID increments and returns the session's event counter.
	NextEventID(ctx context.Context, userID, sessionID int64) (int64, error)

	// EnqueueRequest appends a dapp request and returns its message id.
	EnqueueRequest(ctx context.Context, request domain.TonConnectRequest) (domain.TonConnectRequest, error)
	// Requests returns a session's requests in arrival order.
	Requests(ctx context.Context, userID, sessionID int64) ([]domain.TonConnectRequest, error)
	// RequestsBySession returns a session's requests without a user check. It is
	// the dapp-facing bridge read; the caller must have resolved the session from
	// its unguessable token first.
	RequestsBySession(ctx context.Context, sessionID int64) ([]domain.TonConnectRequest, error)
	// ClaimRequest marks one request claimed (or declined) and returns it.
	ClaimRequest(ctx context.Context, userID, sessionID int64, msgID int, answer []byte, declined bool) (domain.TonConnectRequest, error)
	// SubmitResponse stores the wallet's answer for one request.
	SubmitResponse(ctx context.Context, userID, sessionID int64, msgID int, body []byte) (domain.TonConnectRequest, error)
}
