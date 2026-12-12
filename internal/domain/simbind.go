package domain

import "errors"

var (
	// ErrSIMBindStateInvalid is returned for a malformed SIM-bind state.
	ErrSIMBindStateInvalid = errors.New("sim bind state invalid")
	// ErrSIMBindChallengeInvalid covers an unknown, expired or mismatched
	// outbound challenge token.
	ErrSIMBindChallengeInvalid = errors.New("sim bind challenge invalid")
	// ErrSIMBindCodeInvalid is returned when the submitted phone code does not
	// match the issued challenge.
	ErrSIMBindCodeInvalid = errors.New("sim bind code invalid")
)

// SIMBindState is the account-level SIM-binding status exposed as
// account.simBindState (Layer 237). This deployment has no telephony backend, so
// the state is server-side bookkeeping driven by the client's requests.
type SIMBindState struct {
	UserID     int64
	Bound      bool
	Primary    bool
	Weak       bool
	Required   bool
	Restricted bool
	UntilDate  int
	// PrimaryAuthKey is the hex auth-key id of the session that completed the
	// bind; authorization.sim_bind_primary is projected onto that session only.
	PrimaryAuthKey string
}

// SIMBindSentCode is the protocol-neutral result of account.requestSimBind: the
// hash the client returns to account.confirmSimBind plus the code length.
type SIMBindSentCode struct {
	PhoneCodeHash string
	Length        int
}

// SIMBindChallenge is the protocol-neutral account.simBindChallenge issued by
// account.requestSimBindOutbound (and the incoming requestSimBind code). The
// deployment verification code is never stored here; Confirm compares the
// submitted code against the service's configured code.
type SIMBindChallenge struct {
	UserID        int64
	Token         string
	PhoneCodeHash string
	Expires       int
	Numbers       []string
	// Attempts counts failed verifications for the code/token.
	Attempts int
}

// SIMBindDiagnosticEventCount bounds the diagnostics payload accepted by
// account.reportSimBindDiagnostics.
const SIMBindDiagnosticEventCount = 64

// SIMBindChallengeTTLSeconds is the outbound challenge lifetime.
const SIMBindChallengeTTLSeconds = 300

// MaxSIMBindAttempts bounds failed code/token verifications before the challenge
// is invalidated, matching the login code path's attempt limit.
const MaxSIMBindAttempts = 5
