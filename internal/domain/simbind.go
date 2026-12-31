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
	// Limited reports a client-reported SIM permission/environment restriction.
	Limited bool
	// Prompt is the Layer 239 UI prompt selector ("bind", "permission",
	// "warning" or empty for none).
	Prompt    string
	NextCheck int
	LastSeq   int64
	UntilDate int
	// PrimaryAuthKey is the hex auth-key id of the session that completed the
	// bind; authorization.sim_bind_primary is projected onto that session only.
	PrimaryAuthKey string
}

// SIMBindStatus is the protocol-neutral form of inputSimStatus (Layer 239).
// Only the bounded fields needed for the account.simBindState projection are
// retained; raw slot/environment telemetry is validated at the RPC edge and not
// persisted.
type SIMBindStatus struct {
	Fresh                 bool
	Ambiguous             bool
	PermissionPrompted    bool
	Match                 string
	Trigger               string
	Seq                   int64
	CheckDate             int
	MatchedSubscriptionID int
	Slots                 int
	ActiveSubscription    int
}

const (
	// SIMBindMatchMatched is the simMatchStatusMatched wire outcome.
	SIMBindMatchMatched = "matched"
	// SIMBindMatchNoNumberOnSim is the simMatchStatusNoNumberOnSim outcome.
	SIMBindMatchNoNumberOnSim = "no_number_on_sim"
	// SIMBindMatchNoPermission is the simMatchStatusNoPermission outcome.
	SIMBindMatchNoPermission = "no_permission"
	// SIMBindMatchNumberMismatch is the simMatchStatusNumberMismatch outcome.
	SIMBindMatchNumberMismatch = "number_mismatch"
	// SIMBindMatchSimMissing is the simMatchStatusSimMissing outcome.
	SIMBindMatchSimMissing = "sim_missing"
	// SIMBindMatchUnsupported is the simMatchStatusUnsupported outcome.
	SIMBindMatchUnsupported = "unsupported"
)

const (
	// SIMBindPromptBind selects simBindPromptBind.
	SIMBindPromptBind = "bind"
	// SIMBindPromptPermission selects simBindPromptPermission.
	SIMBindPromptPermission = "permission"
	// SIMBindPromptWarning selects simBindPromptWarning.
	SIMBindPromptWarning = "warning"
	// MaxSIMBindStatusSlots bounds the client-reported SIM slot vector.
	MaxSIMBindStatusSlots = 8
)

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
	UserID int64
	// Kind partitions the challenge flows: "code" (incoming), "token"
	// (outbound) or "native" (Layer 239 requestSimBindNative nonce).
	Kind          string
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
