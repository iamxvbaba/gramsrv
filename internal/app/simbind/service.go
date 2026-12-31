// Package simbind implements the Layer 237 account SIM-bind surface. This
// deployment has no telephony backend, so the service keeps the account-level
// state and the in-flight challenge server-side and verifies the client's code
// against the code configured for this deployment (the same development code the
// login flow uses).
package simbind

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"io"
	"time"

	"go.uber.org/zap"

	"telesrv/internal/domain"
	"telesrv/internal/store"
)

// Config wires the service. Store is required; Code is the deployment's
// verification code; Clock and Rand are injectable for tests. ProjectPrimary
// gates whether a successful bind records the primary-SIM authorization
// projection: it must stay false unless a real verification channel exists.
// Logger is optional (defaults to a no-op logger).
type Config struct {
	Store          store.SIMBindStore
	Code           string
	Clock          func() time.Time
	Rand           func([]byte) (int, error)
	ProjectPrimary bool
	Logger         *zap.Logger
}

// Service owns the SIM-bind state machine.
type Service struct {
	store          store.SIMBindStore
	code           string
	clock          func() time.Time
	rand           func([]byte) (int, error)
	projectPrimary bool
	log            *zap.Logger
}

// New builds a SIM-bind service, applying defaults for the optional fields. It
// returns nil when no Store is configured or the verification code is empty, so a
// miswired deployment fails closed (the RPC family stays unavailable) instead of
// panicking on the first call or serving a code flow that can never succeed.
func New(cfg Config) *Service {
	if cfg.Store == nil || cfg.Code == "" {
		return nil
	}
	service := &Service{store: cfg.Store, code: cfg.Code, clock: cfg.Clock, rand: cfg.Rand, projectPrimary: cfg.ProjectPrimary, log: cfg.Logger}
	if service.clock == nil {
		service.clock = time.Now
	}
	if service.rand == nil {
		service.rand = rand.Read
	}
	if service.log == nil {
		service.log = zap.NewNop()
	}
	return service
}

func (s *Service) now() int {
	return int(s.clock().Unix())
}

func (s *Service) randomHex(n int) (string, error) {
	buf := make([]byte, n)
	// Fill the whole buffer, so a short read from an injected Rand cannot leave the
	// tail zeroed and yield a low-entropy challenge; a reader that makes no progress
	// is an error rather than an infinite loop.
	for filled := 0; filled < n; {
		read, err := s.rand(buf[filled:])
		filled += read
		if err != nil {
			return "", err
		}
		if read == 0 {
			return "", io.ErrUnexpectedEOF
		}
	}
	return hex.EncodeToString(buf), nil
}

// constantTimeEqual compares two secrets without leaking length-independent
// timing beyond the length check.
func constantTimeEqual(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// ProjectPrimary reports whether a successful bind projects
// authorization.sim_bind_primary onto the binding session (the
// TELESRV_SIM_BIND_PROJECT_PRIMARY opt-in).
func (s *Service) ProjectPrimary() bool {
	return s != nil && s.projectPrimary
}

// GetState returns the account's SIM-bind state, defaulting to unbound.
func (s *Service) GetState(ctx context.Context, userID int64) (domain.SIMBindState, error) {
	state, found, err := s.store.GetSIMBindState(ctx, userID)
	if err != nil {
		return domain.SIMBindState{}, err
	}
	if !found {
		return domain.SIMBindState{UserID: userID}, nil
	}
	return state, nil
}

// Request issues a code challenge and returns the hash the client must send back
// to Confirm.
func (s *Service) Request(ctx context.Context, userID int64) (domain.SIMBindSentCode, error) {
	hash, err := s.randomHex(16)
	if err != nil {
		return domain.SIMBindSentCode{}, err
	}
	challenge := domain.SIMBindChallenge{
		UserID:        userID,
		PhoneCodeHash: hash,
		Expires:       s.now() + domain.SIMBindChallengeTTLSeconds,
		Numbers:       []string{},
	}
	if err := s.store.SetSIMBindChallenge(ctx, challenge); err != nil {
		return domain.SIMBindSentCode{}, err
	}
	length := len(s.code)
	if length == 0 {
		length = 5
	}
	return domain.SIMBindSentCode{PhoneCodeHash: hash, Length: length}, nil
}

// Confirm verifies the submitted code and marks the SIM bound. When
// Config.ProjectPrimary is set (a real verification channel) and the auth key is
// supplied, the binding session is recorded so authorization.sim_bind_primary can
// be projected onto it. Failed attempts are counted and the challenge is consumed
// atomically so two concurrent confirms cannot both win.
func (s *Service) Confirm(ctx context.Context, userID int64, phoneCodeHash, phoneCode string, authKeyID [8]byte) (domain.SIMBindState, error) {
	return s.ConfirmWithStatus(ctx, userID, phoneCodeHash, phoneCode, nil, authKeyID)
}

// ConfirmWithStatus verifies the submitted code, marks the SIM bound and, when
// the Layer 239 status payload is present, records its status projection fields
// (limited/prompt/next_check/last_seq) on the resulting state.
func (s *Service) ConfirmWithStatus(ctx context.Context, userID int64, phoneCodeHash, phoneCode string, status *domain.SIMBindStatus, authKeyID [8]byte) (domain.SIMBindState, error) {
	challenge, found, err := s.store.GetSIMBindChallenge(ctx, userID, store.SIMBindMatchPhoneCodeHash)
	if err != nil {
		return domain.SIMBindState{}, err
	}
	// A stale or foreign hash must not touch the current challenge (no attempt
	// burn, no delete).
	if !found || challenge.PhoneCodeHash == "" || !constantTimeEqual(challenge.PhoneCodeHash, phoneCodeHash) {
		return domain.SIMBindState{}, domain.ErrSIMBindChallengeInvalid
	}
	if challenge.Attempts >= domain.MaxSIMBindAttempts {
		// The challenge should have been deleted at the threshold; if that delete
		// failed, a locked challenge must still be unusable.
		s.deleteChallenge(ctx, userID, store.SIMBindMatchPhoneCodeHash, phoneCodeHash)
		return domain.SIMBindState{}, domain.ErrSIMBindChallengeInvalid
	}
	if challenge.Expires != 0 && challenge.Expires < s.now() {
		// Best-effort cleanup of the expired challenge; the expiry check itself is
		// authoritative, so a cleanup failure does not change the response.
		s.deleteChallenge(ctx, userID, store.SIMBindMatchPhoneCodeHash, phoneCodeHash)
		return domain.SIMBindState{}, domain.ErrSIMBindChallengeInvalid
	}
	if s.code == "" || !constantTimeEqual(s.code, phoneCode) {
		// Surface a counting failure rather than accept the guess un-counted.
		if err := s.recordFailedAttempt(ctx, userID, store.SIMBindMatchPhoneCodeHash, phoneCodeHash); err != nil {
			return domain.SIMBindState{}, err
		}
		return domain.SIMBindState{}, domain.ErrSIMBindCodeInvalid
	}
	// Consume the single-use challenge first so that only one concurrent confirm
	// (or a confirm of the current, not a reissued, challenge) can bind. If the
	// bind write then fails, restore the challenge so the client can retry.
	consumed, ok, err := s.store.ConsumeSIMBindChallenge(ctx, userID, store.SIMBindMatchPhoneCodeHash, phoneCodeHash)
	if err != nil {
		return domain.SIMBindState{}, err
	}
	if !ok {
		return domain.SIMBindState{}, domain.ErrSIMBindChallengeInvalid
	}
	// Capture the current state so a post-commit read failure can preserve the
	// challenge-adjacent flags (weak/required/restricted/until_date) that a bind
	// does not touch.
	prev, err := s.GetState(ctx, userID)
	if err != nil {
		s.restoreChallenge(ctx, consumed)
		return domain.SIMBindState{}, err
	}
	if err := s.persistBind(ctx, userID, authKeyID, s.projectPrimary); err != nil {
		s.restoreChallenge(ctx, consumed)
		return domain.SIMBindState{}, err
	}
	// The bind is committed and the challenge consumed. A post-commit read failure
	// must not be reported as a failed bind (the challenge is not restored here),
	// so fall back to the last known state merged with the bind fields.
	state, err := s.GetState(ctx, userID)
	if err != nil {
		state = mergeBoundState(prev, userID, authKeyID, s.projectPrimary)
	}
	if status != nil {
		s.applyStatusProjection(ctx, userID, status, &state)
	}
	return state, nil
}

// RequestOutbound issues the outbound challenge (token + expiry) the client
// answers with ConfirmOutbound.
func (s *Service) RequestOutbound(ctx context.Context, userID int64) (domain.SIMBindChallenge, error) {
	token, err := s.randomHex(16)
	if err != nil {
		return domain.SIMBindChallenge{}, err
	}
	challenge := domain.SIMBindChallenge{
		UserID:  userID,
		Token:   token,
		Expires: s.now() + domain.SIMBindChallengeTTLSeconds,
		Numbers: []string{},
	}
	if err := s.store.SetSIMBindChallenge(ctx, challenge); err != nil {
		return domain.SIMBindChallenge{}, err
	}
	return challenge, nil
}

// ConfirmOutbound verifies the outbound token and marks the SIM bound. Like
// Confirm, it records the binding session for authorization.sim_bind_primary when
// Config.ProjectPrimary is set. The challenge is consumed atomically so a replay
// or concurrent confirm is rejected.
func (s *Service) ConfirmOutbound(ctx context.Context, userID int64, token string, authKeyID [8]byte) (domain.SIMBindState, error) {
	challenge, found, err := s.store.GetSIMBindChallenge(ctx, userID, store.SIMBindMatchToken)
	if err != nil {
		return domain.SIMBindState{}, err
	}
	if !found || challenge.Token == "" {
		return domain.SIMBindState{}, domain.ErrSIMBindChallengeInvalid
	}
	if challenge.Attempts >= domain.MaxSIMBindAttempts {
		// The challenge should have been deleted at the threshold; if that delete
		// failed, a locked challenge must still be unusable.
		s.deleteChallenge(ctx, userID, store.SIMBindMatchToken, challenge.Token)
		return domain.SIMBindState{}, domain.ErrSIMBindChallengeInvalid
	}
	if !constantTimeEqual(challenge.Token, token) {
		// Surface a counting failure rather than accept the guess un-counted; the
		// stored token identifies the challenge to increment/invalidate.
		if err := s.recordFailedAttempt(ctx, userID, store.SIMBindMatchToken, challenge.Token); err != nil {
			return domain.SIMBindState{}, err
		}
		return domain.SIMBindState{}, domain.ErrSIMBindChallengeInvalid
	}
	if challenge.Expires != 0 && challenge.Expires < s.now() {
		s.deleteChallenge(ctx, userID, store.SIMBindMatchToken, token)
		return domain.SIMBindState{}, domain.ErrSIMBindChallengeInvalid
	}
	// Consume first; only the winner binds (see Confirm).
	consumed, ok, err := s.store.ConsumeSIMBindChallenge(ctx, userID, store.SIMBindMatchToken, token)
	if err != nil {
		return domain.SIMBindState{}, err
	}
	if !ok {
		return domain.SIMBindState{}, domain.ErrSIMBindChallengeInvalid
	}
	// See Confirm: capture the current state so a post-commit read failure
	// preserves the challenge-adjacent flags.
	prev, err := s.GetState(ctx, userID)
	if err != nil {
		s.restoreChallenge(ctx, consumed)
		return domain.SIMBindState{}, err
	}
	if err := s.persistBind(ctx, userID, authKeyID, s.projectPrimary); err != nil {
		s.restoreChallenge(ctx, consumed)
		return domain.SIMBindState{}, err
	}
	// See Confirm: the bind is committed, so a post-commit read failure falls back
	// to the last known state merged with the bind fields.
	state, err := s.GetState(ctx, userID)
	if err != nil {
		return mergeBoundState(prev, userID, authKeyID, s.projectPrimary), nil
	}
	return state, nil
}

// restoreChallenge puts a consumed challenge back after a failed bind, logging a
// failure so a lost still-valid challenge is observable (the client then has to
// re-request it).
func (s *Service) restoreChallenge(ctx context.Context, consumed domain.SIMBindChallenge) {
	if err := s.store.RestoreSIMBindChallenge(ctx, consumed); err != nil {
		s.log.Warn("restore sim bind challenge failed",
			zap.Int64("user_id", consumed.UserID), zap.Error(err))
	}
}

// deleteChallenge is a best-effort cleanup of an expired challenge, logged so a
// store failure is visible.
func (s *Service) deleteChallenge(ctx context.Context, userID int64, match store.SIMBindChallengeMatch, value string) {
	if err := s.store.DeleteSIMBindChallenge(ctx, userID, match, value); err != nil {
		s.log.Warn("delete sim bind challenge failed", zap.Int64("user_id", userID), zap.Error(err))
	}
}

// persistBind writes the bind fields and clears weak via a targeted update (so it
// cannot clobber a concurrent required/restricted update). It must not read state:
// a successful write followed by a failed read would otherwise look like a failed
// bind and cause the caller to resurrect the consumed challenge. A bind with no
// session (empty authKeyID) is recorded as non-primary, so Primary and
// PrimaryAuthKey stay consistent and the projection is never half-set.
func (s *Service) persistBind(ctx context.Context, userID int64, authKeyID [8]byte, primary bool) error {
	primaryAuthKey := ""
	if authKeyID != ([8]byte{}) {
		primaryAuthKey = hex.EncodeToString(authKeyID[:])
	} else {
		primary = false
	}
	return s.store.MarkSIMBindBound(ctx, userID, primary, primaryAuthKey)
}

// mergeBoundState overlays the just-committed bind onto the last known state. It
// is used when the post-commit read fails so a committed bind is not reported as
// failed while preserving the state fields a bind does not touch (required/
// restricted/until_date). A verified bind clears weak, matching MarkSIMBindBound.
// Only a primary bind with a session records the binding session, matching
// persistBind.
func mergeBoundState(prev domain.SIMBindState, userID int64, authKeyID [8]byte, primary bool) domain.SIMBindState {
	out := prev
	out.UserID = userID
	out.Bound = true
	out.Weak = false
	if primary && authKeyID != ([8]byte{}) {
		out.Primary = true
		out.PrimaryAuthKey = hex.EncodeToString(authKeyID[:])
	}
	return out
}

// recordFailedAttempt increments the matching challenge's failure counter and
// invalidates it once MaxSIMBindAttempts is reached, bounding brute-force guesses
// without touching a challenge that was reissued in the meantime.
func (s *Service) recordFailedAttempt(ctx context.Context, userID int64, match store.SIMBindChallengeMatch, value string) error {
	attempts, found, err := s.store.IncrementSIMBindChallengeAttempts(ctx, userID, match, value)
	if err != nil {
		return err
	}
	if found && attempts >= domain.MaxSIMBindAttempts {
		return s.store.DeleteSIMBindChallenge(ctx, userID, match, value)
	}
	return nil
}

// ReportState records a client-reported SIM change and returns the resulting
// state. Only an explicit sim_changed weakens a bound state (applied atomically,
// so it cannot clobber a concurrent bind); the optional sim_present flag is
// informational and cannot express "absent" under the TL `sim_present:flags.0?true`
// schema (its absence is indistinguishable from an unreported value).
func (s *Service) ReportState(ctx context.Context, userID int64, simChanged bool) (domain.SIMBindState, error) {
	if !simChanged {
		return s.GetState(ctx, userID)
	}
	// Capture the current state first, so a post-write read failure can report the
	// committed weaken instead of a failed write that actually succeeded (the same
	// approach Confirm uses).
	prev, err := s.GetState(ctx, userID)
	if err != nil {
		return domain.SIMBindState{}, err
	}
	if err := s.store.MarkSIMBindWeak(ctx, userID); err != nil {
		return domain.SIMBindState{}, err
	}
	state, err := s.GetState(ctx, userID)
	if err != nil {
		// The write is committed, but MarkSIMBindWeak is a no-op on an unbound
		// account (both stores only weaken a bound row), so only overlay weak when
		// the snapshot was bound; otherwise the committed write changed nothing.
		if prev.Bound {
			prev.Weak = true
		}
		return prev, nil
	}
	return state, nil
}

// ReportDiagnostics accepts a bounded batch of client diagnostics and returns the
// current state. The payload is intentionally not persisted: this deployment
// keeps no SIM diagnostic history.
func (s *Service) ReportDiagnostics(ctx context.Context, userID int64, events int) (domain.SIMBindState, error) {
	if events <= 0 || events > domain.SIMBindDiagnosticEventCount {
		return domain.SIMBindState{UserID: userID}, domain.ErrSIMBindStateInvalid
	}
	return s.GetState(ctx, userID)
}

// RequestNative issues the Layer 239 native SIM-binding challenge nonce the
// client answers with ConfirmNative.
func (s *Service) RequestNative(ctx context.Context, userID int64) (domain.SIMBindChallenge, error) {
	nonce, err := s.randomHex(16)
	if err != nil {
		return domain.SIMBindChallenge{}, err
	}
	challenge := domain.SIMBindChallenge{
		UserID:  userID,
		Kind:    string(store.SIMBindChallengeKindNative),
		Token:   nonce,
		Expires: s.now() + domain.SIMBindChallengeTTLSeconds,
		Numbers: []string{},
	}
	if err := s.store.SetSIMBindChallenge(ctx, challenge); err != nil {
		return domain.SIMBindChallenge{}, err
	}
	return challenge, nil
}

// ConfirmNative verifies the native challenge nonce. A matched SIM status binds
// the account (respecting Config.ProjectPrimary for the primary-session
// projection); any other status only records the status projection fields.
func (s *Service) ConfirmNative(ctx context.Context, userID int64, nonce string, status domain.SIMBindStatus, authKeyID [8]byte) (domain.SIMBindState, error) {
	if !validSIMBindStatus(status) {
		return domain.SIMBindState{}, domain.ErrSIMBindStateInvalid
	}
	challenge, found, err := s.store.GetSIMBindChallenge(ctx, userID, store.SIMBindMatchNonce)
	if err != nil {
		return domain.SIMBindState{}, err
	}
	if !found || challenge.Token == "" {
		return domain.SIMBindState{}, domain.ErrSIMBindChallengeInvalid
	}
	if challenge.Attempts >= domain.MaxSIMBindAttempts {
		s.deleteChallenge(ctx, userID, store.SIMBindMatchNonce, challenge.Token)
		return domain.SIMBindState{}, domain.ErrSIMBindChallengeInvalid
	}
	if !constantTimeEqual(challenge.Token, nonce) {
		if err := s.recordFailedAttempt(ctx, userID, store.SIMBindMatchNonce, challenge.Token); err != nil {
			return domain.SIMBindState{}, err
		}
		return domain.SIMBindState{}, domain.ErrSIMBindChallengeInvalid
	}
	if challenge.Expires != 0 && challenge.Expires < s.now() {
		s.deleteChallenge(ctx, userID, store.SIMBindMatchNonce, nonce)
		return domain.SIMBindState{}, domain.ErrSIMBindChallengeInvalid
	}
	consumed, ok, err := s.store.ConsumeSIMBindChallenge(ctx, userID, store.SIMBindMatchNonce, nonce)
	if err != nil {
		return domain.SIMBindState{}, err
	}
	if !ok {
		return domain.SIMBindState{}, domain.ErrSIMBindChallengeInvalid
	}
	prev, err := s.GetState(ctx, userID)
	if err != nil {
		s.restoreChallenge(ctx, consumed)
		return domain.SIMBindState{}, err
	}
	bound := status.Match == domain.SIMBindMatchMatched
	if bound {
		if err := s.persistBind(ctx, userID, authKeyID, s.projectPrimary); err != nil {
			s.restoreChallenge(ctx, consumed)
			return domain.SIMBindState{}, err
		}
	}
	state, readErr := s.GetState(ctx, userID)
	if readErr != nil {
		if bound {
			state = mergeBoundState(prev, userID, authKeyID, s.projectPrimary)
		} else {
			state = prev
		}
	}
	if bound {
		state.Bound = true
		state.Weak = false
		if s.projectPrimary && authKeyID != ([8]byte{}) {
			state.Primary = true
			state.PrimaryAuthKey = hex.EncodeToString(authKeyID[:])
		}
	}
	s.applyStatusProjection(ctx, userID, &status, &state)
	return state, nil
}

// ReportStatus records a client-reported Layer 239 InputSimStatus and returns
// the updated state. A matched status clears the prompt/limit; other outcomes
// set the corresponding prompt selector and limited flag.
func (s *Service) ReportStatus(ctx context.Context, userID int64, status domain.SIMBindStatus) (domain.SIMBindState, error) {
	if !validSIMBindStatus(status) {
		return domain.SIMBindState{}, domain.ErrSIMBindStateInvalid
	}
	limited, prompt, nextCheck, lastSeq := simBindStatusFields(status)
	if err := s.store.UpdateSIMBindStatus(ctx, userID, limited, prompt, nextCheck, lastSeq); err != nil {
		return domain.SIMBindState{}, err
	}
	state, err := s.GetState(ctx, userID)
	if err != nil {
		return domain.SIMBindState{UserID: userID, Limited: limited, Prompt: prompt, NextCheck: nextCheck, LastSeq: lastSeq}, nil
	}
	state.Limited = limited
	state.Prompt = prompt
	state.NextCheck = nextCheck
	state.LastSeq = lastSeq
	return state, nil
}

func validSIMBindStatus(status domain.SIMBindStatus) bool {
	switch status.Match {
	case domain.SIMBindMatchMatched,
		domain.SIMBindMatchNoNumberOnSim,
		domain.SIMBindMatchNoPermission,
		domain.SIMBindMatchNumberMismatch,
		domain.SIMBindMatchSimMissing,
		domain.SIMBindMatchUnsupported:
		return true
	default:
		return false
	}
}

func simBindStatusFields(status domain.SIMBindStatus) (limited bool, prompt string, nextCheck int, lastSeq int64) {
	nextCheck = status.CheckDate
	lastSeq = status.Seq
	switch status.Match {
	case domain.SIMBindMatchMatched:
		prompt = ""
	case domain.SIMBindMatchNoPermission:
		prompt = domain.SIMBindPromptPermission
		limited = true
	case domain.SIMBindMatchNumberMismatch, domain.SIMBindMatchNoNumberOnSim,
		domain.SIMBindMatchSimMissing, domain.SIMBindMatchUnsupported:
		prompt = domain.SIMBindPromptWarning
		if status.Match == domain.SIMBindMatchUnsupported {
			limited = true
		}
	default:
		prompt = domain.SIMBindPromptBind
	}
	if status.Ambiguous {
		limited = true
	}
	return limited, prompt, nextCheck, lastSeq
}

func (s *Service) applyStatusProjection(ctx context.Context, userID int64, status *domain.SIMBindStatus, state *domain.SIMBindState) {
	if status == nil || state == nil {
		return
	}
	limited, prompt, nextCheck, lastSeq := simBindStatusFields(*status)
	if err := s.store.UpdateSIMBindStatus(ctx, userID, limited, prompt, nextCheck, lastSeq); err != nil {
		s.log.Warn("update sim bind status projection failed",
			zap.Int64("user_id", userID), zap.Error(err))
	}
	state.Limited = limited
	state.Prompt = prompt
	state.NextCheck = nextCheck
	state.LastSeq = lastSeq
}
