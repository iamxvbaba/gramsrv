package domain

import "errors"

const (
	// MaxNoPaidMessagesTokenLength bounds inbound import token strings.
	MaxNoPaidMessagesTokenLength = 256
	// MaxNoPaidMessagesTokensPerOwner bounds retained export rows per account.
	MaxNoPaidMessagesTokensPerOwner = 64
	// MaxPollVoteReadStatesPerUser bounds per-account poll-vote read boundaries.
	MaxPollVoteReadStatesPerUser = 256
	// NoPaidMessagesTokenTemporaryTTLSeconds is the lifetime of a token exported
	// with temporary=true. Permanent tokens omit the expires field.
	NoPaidMessagesTokenTemporaryTTLSeconds = 3600
)

var (
	// ErrNoPaidMessagesTokenInvalid covers malformed, unknown, revoked and
	// expired exemption tokens.
	ErrNoPaidMessagesTokenInvalid = errors.New("no paid messages token invalid")
	// ErrNoPaidMessagesTokenUnavailable means the configured privacy store does
	// not persist exemption tokens.
	ErrNoPaidMessagesTokenUnavailable = errors.New("no paid messages token unavailable")
)

// NoPaidMessagesToken is a stored exemption-token record. Only the SHA-256
// digest of the token string is persisted; the plaintext token is returned
// once by export.
type NoPaidMessagesToken struct {
	OwnerUserID int64
	TokenHash   [32]byte
	Expires     int
	Temporary   bool
	Revoked     bool
	CreatedAt   int
}
