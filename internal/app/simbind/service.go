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
	"time"

	"telesrv/internal/domain"
	"telesrv/internal/store"
)

// Config wires the service. Store is required; Code is the deployment's
// verification code; Clock and Rand are injectable for tests.
type Config struct {
	Store store.SIMBindStore
	Code  string
	Clock func() time.Time
	Rand  func([]byte) (int, error)
}

// Service owns the SIM-bind state machine.
type Service struct {
	store store.SIMBindStore
	code  string
	clock func() time.Time
	rand  func([]byte) (int, error)
}

// New builds a SIM-bind service, applying defaults for the optional fields.
func New(cfg Config) *Service {
	service := &Service{store: cfg.Store, code: cfg.Code, clock: cfg.Clock, rand: cfg.Rand}
	if service.clock == nil {
		service.clock = time.Now
	}
	if service.rand == nil {
		service.rand = rand.Read
	}
	return service
}

func (s *Service) now() int {
	return int(s.clock().Unix())
}

func (s *Service) randomHex(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := s.rand(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// constantTimeEqual compares two secrets without leaking length-independent
// timing beyond the length check.
func constantTimeEqual(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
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
		Code:          s.code,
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

// Confirm verifies the submitted code and marks the SIM bound as primary. The
// auth key that completed the bind is recorded so authorization.sim_bind_primary
// can be projected onto that session.
func (s *Service) Confirm(ctx context.Context, userID int64, phoneCodeHash, phoneCode string, authKeyID [8]byte) (domain.SIMBindState, error) {
	challenge, found, err := s.store.GetSIMBindChallenge(ctx, userID)
	if err != nil {
		return domain.SIMBindState{}, err
	}
	if !found || challenge.PhoneCodeHash == "" || !constantTimeEqual(challenge.PhoneCodeHash, phoneCodeHash) {
		return domain.SIMBindState{}, domain.ErrSIMBindChallengeInvalid
	}
	if challenge.Expires != 0 && challenge.Expires < s.now() {
		_ = s.store.DeleteSIMBindChallenge(ctx, userID)
		return domain.SIMBindState{}, domain.ErrSIMBindChallengeInvalid
	}
	if challenge.Code == "" || !constantTimeEqual(challenge.Code, phoneCode) {
		return domain.SIMBindState{}, domain.ErrSIMBindCodeInvalid
	}
	state, err := s.GetState(ctx, userID)
	if err != nil {
		return domain.SIMBindState{}, err
	}
	state.Bound = true
	state.Primary = true
	if authKeyID != ([8]byte{}) {
		state.PrimaryAuthKey = hex.EncodeToString(authKeyID[:])
	}
	if err := s.store.SetSIMBindState(ctx, state); err != nil {
		return domain.SIMBindState{}, err
	}
	if err := s.store.DeleteSIMBindChallenge(ctx, userID); err != nil {
		return domain.SIMBindState{}, err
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

// ConfirmOutbound verifies the outbound token and marks the SIM bound.
func (s *Service) ConfirmOutbound(ctx context.Context, userID int64, token string, authKeyID [8]byte) (domain.SIMBindState, error) {
	challenge, found, err := s.store.GetSIMBindChallenge(ctx, userID)
	if err != nil {
		return domain.SIMBindState{}, err
	}
	if !found || challenge.Token == "" || !constantTimeEqual(challenge.Token, token) {
		return domain.SIMBindState{}, domain.ErrSIMBindChallengeInvalid
	}
	if challenge.Expires != 0 && challenge.Expires < s.now() {
		_ = s.store.DeleteSIMBindChallenge(ctx, userID)
		return domain.SIMBindState{}, domain.ErrSIMBindChallengeInvalid
	}
	state, err := s.GetState(ctx, userID)
	if err != nil {
		return domain.SIMBindState{}, err
	}
	state.Bound = true
	if authKeyID != ([8]byte{}) {
		state.PrimaryAuthKey = hex.EncodeToString(authKeyID[:])
	}
	if err := s.store.SetSIMBindState(ctx, state); err != nil {
		return domain.SIMBindState{}, err
	}
	if err := s.store.DeleteSIMBindChallenge(ctx, userID); err != nil {
		return domain.SIMBindState{}, err
	}
	return state, nil
}

// ReportState records a client-reported SIM presence/change and returns the
// resulting state. A reported change weakens a previously primary binding.
func (s *Service) ReportState(ctx context.Context, userID int64, simPresent, simChanged bool) (domain.SIMBindState, error) {
	state, err := s.GetState(ctx, userID)
	if err != nil {
		return domain.SIMBindState{}, err
	}
	if simChanged && state.Bound {
		state.Weak = true
	}
	if !simPresent && state.Bound {
		state.Weak = true
	}
	if err := s.store.SetSIMBindState(ctx, state); err != nil {
		return domain.SIMBindState{}, err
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
