package simbind

import (
	"context"
	"errors"
	"testing"
	"time"

	"telesrv/internal/domain"
	"telesrv/internal/store/memory"
)

func fixedRand(buf []byte) (int, error) {
	for i := range buf {
		buf[i] = byte(i + 1)
	}
	return len(buf), nil
}

// New with no store or an empty verification code returns nil so a miswired
// deployment fails closed instead of panicking or serving a code flow that can
// never succeed.
func TestNewMisconfiguredReturnsNil(t *testing.T) {
	if svc := New(Config{}); svc != nil {
		t.Fatalf("New(no store) = %v, want nil", svc)
	}
	if svc := New(Config{Store: memory.NewSIMBindStore()}); svc != nil {
		t.Fatalf("New(no code) = %v, want nil", svc)
	}
}

func newTestService(t *testing.T) (*Service, *time.Time) {
	t.Helper()
	now := time.Unix(1_700_000_000, 0)
	service := New(Config{
		Store:          memory.NewSIMBindStore(),
		Code:           "12345",
		Clock:          func() time.Time { return now },
		Rand:           fixedRand,
		ProjectPrimary: true,
	})
	return service, &now
}

// A Rand that returns a short read must fail rather than leave the challenge
// buffer partly zeroed (a low-entropy token/hash).
func TestRequestRejectsShortRandomRead(t *testing.T) {
	service := New(Config{
		Store: memory.NewSIMBindStore(),
		Code:  "12345",
		Clock: func() time.Time { return time.Unix(1_700_000_000, 0) },
		Rand:  func(buf []byte) (int, error) { return len(buf) / 2, nil },
	})
	if _, err := service.Request(context.Background(), 7); err == nil {
		t.Fatal("Request succeeded with a short random read, want an error")
	}
}

func TestConfirmBindsPrimary(t *testing.T) {
	ctx := context.Background()
	service, _ := newTestService(t)

	sent, err := service.Request(ctx, 7)
	if err != nil || sent.PhoneCodeHash == "" || sent.Length != 5 {
		t.Fatalf("Request = %#v, %v", sent, err)
	}
	if _, err := service.Confirm(ctx, 7, sent.PhoneCodeHash, "00000", [8]byte{1}); !errors.Is(err, domain.ErrSIMBindCodeInvalid) {
		t.Fatalf("wrong code err = %v, want ErrSIMBindCodeInvalid", err)
	}
	state, err := service.Confirm(ctx, 7, sent.PhoneCodeHash, "12345", [8]byte{1})
	if err != nil {
		t.Fatalf("Confirm: %v", err)
	}
	if !state.Bound || !state.Primary {
		t.Fatalf("state = %#v, want bound primary", state)
	}
	if state.PrimaryAuthKey == "" {
		t.Fatal("PrimaryAuthKey not recorded")
	}
	// The challenge is consumed, so a replay fails.
	if _, err := service.Confirm(ctx, 7, sent.PhoneCodeHash, "12345", [8]byte{1}); !errors.Is(err, domain.ErrSIMBindChallengeInvalid) {
		t.Fatalf("replay err = %v, want ErrSIMBindChallengeInvalid", err)
	}
}

func TestConfirmLocksAfterMaxAttempts(t *testing.T) {
	ctx := context.Background()
	service, _ := newTestService(t)
	sent, err := service.Request(ctx, 7)
	if err != nil {
		t.Fatalf("Request: %v", err)
	}
	for i := 0; i < domain.MaxSIMBindAttempts; i++ {
		if _, err := service.Confirm(ctx, 7, sent.PhoneCodeHash, "00000", [8]byte{1}); !errors.Is(err, domain.ErrSIMBindCodeInvalid) {
			t.Fatalf("attempt %d err = %v, want ErrSIMBindCodeInvalid", i, err)
		}
	}
	// The challenge is invalidated at the threshold, so even the correct code
	// now fails with the challenge error.
	if _, err := service.Confirm(ctx, 7, sent.PhoneCodeHash, "12345", [8]byte{1}); !errors.Is(err, domain.ErrSIMBindChallengeInvalid) {
		t.Fatalf("after max attempts err = %v, want ErrSIMBindChallengeInvalid", err)
	}
}

// The outbound token confirm is bounded by the same attempt cap as the code
// confirm: repeated wrong tokens invalidate the challenge at the threshold.
func TestConfirmOutboundLocksAfterMaxAttempts(t *testing.T) {
	ctx := context.Background()
	service, _ := newTestService(t)
	challenge, err := service.RequestOutbound(ctx, 7)
	if err != nil {
		t.Fatalf("RequestOutbound: %v", err)
	}
	for i := 0; i < domain.MaxSIMBindAttempts; i++ {
		if _, err := service.ConfirmOutbound(ctx, 7, "wrong-token", [8]byte{1}); !errors.Is(err, domain.ErrSIMBindChallengeInvalid) {
			t.Fatalf("attempt %d err = %v, want ErrSIMBindChallengeInvalid", i, err)
		}
	}
	// The challenge is invalidated at the threshold, so even the correct token
	// now fails with the challenge error.
	if _, err := service.ConfirmOutbound(ctx, 7, challenge.Token, [8]byte{1}); !errors.Is(err, domain.ErrSIMBindChallengeInvalid) {
		t.Fatalf("after max attempts err = %v, want ErrSIMBindChallengeInvalid", err)
	}
}

// A challenge loaded with attempts already at the cap (e.g. the threshold delete
// failed) is rejected even for the correct secret, so the cap does not depend on
// the delete succeeding.
func TestConfirmRejectsLockedChallenge(t *testing.T) {
	ctx := context.Background()
	st := memory.NewSIMBindStore()
	if err := st.SetSIMBindChallenge(ctx, domain.SIMBindChallenge{UserID: 7, PhoneCodeHash: "h", Attempts: domain.MaxSIMBindAttempts}); err != nil {
		t.Fatalf("SetSIMBindChallenge: %v", err)
	}
	service := New(Config{Store: st, Code: "12345", Clock: func() time.Time { return time.Unix(1_700_000_000, 0) }, Rand: fixedRand})
	if _, err := service.Confirm(ctx, 7, "h", "12345", [8]byte{1}); !errors.Is(err, domain.ErrSIMBindChallengeInvalid) {
		t.Fatalf("Confirm locked challenge err = %v, want ErrSIMBindChallengeInvalid", err)
	}
}

func TestConfirmOutboundRejectsLockedChallenge(t *testing.T) {
	ctx := context.Background()
	st := memory.NewSIMBindStore()
	if err := st.SetSIMBindChallenge(ctx, domain.SIMBindChallenge{UserID: 7, Token: "t", Attempts: domain.MaxSIMBindAttempts}); err != nil {
		t.Fatalf("SetSIMBindChallenge: %v", err)
	}
	service := New(Config{Store: st, Code: "12345", Clock: func() time.Time { return time.Unix(1_700_000_000, 0) }, Rand: fixedRand})
	if _, err := service.ConfirmOutbound(ctx, 7, "t", [8]byte{1}); !errors.Is(err, domain.ErrSIMBindChallengeInvalid) {
		t.Fatalf("ConfirmOutbound locked challenge err = %v, want ErrSIMBindChallengeInvalid", err)
	}
}

// Confirming a stale challenge hash must not consume a challenge that was
// reissued in the meantime (the consume is identity-matched).
func TestConfirmDoesNotConsumeReissuedChallenge(t *testing.T) {
	ctx := context.Background()
	counter := 0
	randFn := func(buf []byte) (int, error) {
		counter++
		for i := range buf {
			buf[i] = byte(counter)
		}
		return len(buf), nil
	}
	service := New(Config{
		Store: memory.NewSIMBindStore(),
		Code:  "12345",
		Clock: func() time.Time { return time.Unix(1_700_000_000, 0) },
		Rand:  randFn,
	})
	first, err := service.Request(ctx, 7)
	if err != nil {
		t.Fatalf("first Request: %v", err)
	}
	second, err := service.Request(ctx, 7)
	if err != nil {
		t.Fatalf("second Request: %v", err)
	}
	if first.PhoneCodeHash == second.PhoneCodeHash {
		t.Fatal("test rand did not produce distinct challenges")
	}
	// The stale hash must be rejected without consuming the reissued challenge.
	if _, err := service.Confirm(ctx, 7, first.PhoneCodeHash, "12345", [8]byte{1}); !errors.Is(err, domain.ErrSIMBindChallengeInvalid) {
		t.Fatalf("stale hash err = %v, want ErrSIMBindChallengeInvalid", err)
	}
	if _, err := service.Confirm(ctx, 7, second.PhoneCodeHash, "12345", [8]byte{1}); err != nil {
		t.Fatalf("reissued challenge was consumed: %v", err)
	}
}

func TestConfirmRejectsUnknownHash(t *testing.T) {
	service, _ := newTestService(t)
	if _, err := service.Confirm(context.Background(), 7, "nope", "12345", [8]byte{1}); !errors.Is(err, domain.ErrSIMBindChallengeInvalid) {
		t.Fatalf("err = %v, want ErrSIMBindChallengeInvalid", err)
	}
}

func TestConfirmRejectsExpiredChallenge(t *testing.T) {
	ctx := context.Background()
	service, now := newTestService(t)
	sent, err := service.Request(ctx, 7)
	if err != nil {
		t.Fatalf("Request: %v", err)
	}
	*now = now.Add(time.Duration(domain.SIMBindChallengeTTLSeconds+1) * time.Second)
	if _, err := service.Confirm(ctx, 7, sent.PhoneCodeHash, "12345", [8]byte{1}); !errors.Is(err, domain.ErrSIMBindChallengeInvalid) {
		t.Fatalf("expired err = %v, want ErrSIMBindChallengeInvalid", err)
	}
}

func TestOutboundRoundTrip(t *testing.T) {
	ctx := context.Background()
	service, _ := newTestService(t)

	challenge, err := service.RequestOutbound(ctx, 9)
	if err != nil || challenge.Token == "" || challenge.Numbers == nil {
		t.Fatalf("RequestOutbound = %#v, %v", challenge, err)
	}
	if _, err := service.ConfirmOutbound(ctx, 9, "wrong", [8]byte{1}); !errors.Is(err, domain.ErrSIMBindChallengeInvalid) {
		t.Fatalf("bad token err = %v", err)
	}
	state, err := service.ConfirmOutbound(ctx, 9, challenge.Token, [8]byte{1})
	if err != nil || !state.Bound {
		t.Fatalf("ConfirmOutbound = %#v, %v", state, err)
	}
}

func TestReportStateWeakensBound(t *testing.T) {
	ctx := context.Background()
	service, _ := newTestService(t)
	sent, _ := service.Request(ctx, 7)
	if _, err := service.Confirm(ctx, 7, sent.PhoneCodeHash, "12345", [8]byte{1}); err != nil {
		t.Fatalf("Confirm: %v", err)
	}
	state, err := service.ReportState(ctx, 7, true)
	if err != nil {
		t.Fatalf("ReportState: %v", err)
	}
	if !state.Weak {
		t.Fatalf("state = %#v, want weak after a SIM change", state)
	}
}

// A fresh, verified bind clears the weak flag a prior report set, so the primary
// projection can be restored.
func TestRebindClearsWeak(t *testing.T) {
	ctx := context.Background()
	service, _ := newTestService(t)
	sent, _ := service.Request(ctx, 7)
	if _, err := service.Confirm(ctx, 7, sent.PhoneCodeHash, "12345", [8]byte{1}); err != nil {
		t.Fatalf("Confirm: %v", err)
	}
	if _, err := service.ReportState(ctx, 7, true); err != nil {
		t.Fatalf("ReportState: %v", err)
	}
	sent2, _ := service.Request(ctx, 7)
	if _, err := service.Confirm(ctx, 7, sent2.PhoneCodeHash, "12345", [8]byte{1}); err != nil {
		t.Fatalf("re-Confirm: %v", err)
	}
	state, _ := service.GetState(ctx, 7)
	if state.Weak {
		t.Fatalf("state = %#v, want weak cleared by a verified re-bind", state)
	}
}

func TestReportDiagnosticsBounds(t *testing.T) {
	ctx := context.Background()
	service, _ := newTestService(t)
	if _, err := service.ReportDiagnostics(ctx, 7, 0); !errors.Is(err, domain.ErrSIMBindStateInvalid) {
		t.Fatalf("zero events err = %v, want ErrSIMBindStateInvalid", err)
	}
	if _, err := service.ReportDiagnostics(ctx, 7, domain.SIMBindDiagnosticEventCount+1); !errors.Is(err, domain.ErrSIMBindStateInvalid) {
		t.Fatalf("too many events err = %v, want ErrSIMBindStateInvalid", err)
	}
	if _, err := service.ReportDiagnostics(ctx, 7, 1); err != nil {
		t.Fatalf("valid diagnostics: %v", err)
	}
}

// The incoming-code and outbound-token challenges are separate rows, so issuing
// one does not invalidate the other.
func TestIncomingAndOutboundChallengesCoexist(t *testing.T) {
	ctx := context.Background()
	service, _ := newTestService(t)
	incoming, err := service.Request(ctx, 7)
	if err != nil {
		t.Fatalf("Request: %v", err)
	}
	outbound, err := service.RequestOutbound(ctx, 7)
	if err != nil {
		t.Fatalf("RequestOutbound: %v", err)
	}
	if _, err := service.Confirm(ctx, 7, incoming.PhoneCodeHash, "12345", [8]byte{1}); err != nil {
		t.Fatalf("incoming confirm after outbound request: %v", err)
	}
	if _, err := service.ConfirmOutbound(ctx, 7, outbound.Token, [8]byte{1}); err != nil {
		t.Fatalf("outbound confirm: %v", err)
	}
}

// countFailGetState wraps the memory store and fails GetSIMBindState on a chosen
// call, so a post-commit read failure can be exercised.
type countFailGetState struct {
	*memory.SIMBindStore
	calls      int
	failOnCall int
}

func (s *countFailGetState) GetSIMBindState(ctx context.Context, userID int64) (domain.SIMBindState, bool, error) {
	s.calls++
	if s.failOnCall > 0 && s.calls == s.failOnCall {
		return domain.SIMBindState{}, false, errors.New("injected read failure")
	}
	return s.SIMBindStore.GetSIMBindState(ctx, userID)
}

// A post-commit read failure must report the committed bind while preserving the
// state fields a bind does not touch (here: until_date) and clearing weak.
func TestConfirmReadFailurePreservesFlags(t *testing.T) {
	ctx := context.Background()
	store := &countFailGetState{SIMBindStore: memory.NewSIMBindStore()}
	service := New(Config{Store: store, Code: "12345", Clock: func() time.Time { return time.Unix(1_700_000_000, 0) }, Rand: fixedRand, ProjectPrimary: true})

	sent, _ := service.Request(ctx, 7)
	if _, err := service.Confirm(ctx, 7, sent.PhoneCodeHash, "12345", [8]byte{1}); err != nil {
		t.Fatalf("Confirm: %v", err)
	}
	// A weak, time-limited state the bind must clear/preserve respectively.
	if err := store.SIMBindStore.SetSIMBindState(ctx, domain.SIMBindState{UserID: 7, Bound: true, Primary: true, Weak: true, UntilDate: 123}); err != nil {
		t.Fatalf("SetSIMBindState: %v", err)
	}
	// The next Confirm reads GetState twice (pre-bind, post-bind); fail the
	// post-bind read.
	store.failOnCall = store.calls + 2
	sent2, _ := service.Request(ctx, 7)
	state, err := service.Confirm(ctx, 7, sent2.PhoneCodeHash, "12345", [8]byte{1})
	if err != nil {
		t.Fatalf("Confirm with failing post-read: %v", err)
	}
	if !state.Bound || !state.Primary {
		t.Fatalf("state = %#v, want bound primary despite the read failure", state)
	}
	if state.Weak {
		t.Fatalf("state = %#v, want weak cleared across the read failure", state)
	}
	if state.UntilDate != 123 {
		t.Fatalf("state = %#v, want until_date preserved across the read failure", state)
	}
}

// reportSimState commits the weaken before reading the result; a post-write read
// failure reports the committed weak state rather than a failed write.
func TestReportStateReadFailureReportsCommittedWeak(t *testing.T) {
	ctx := context.Background()
	store := &countFailGetState{SIMBindStore: memory.NewSIMBindStore()}
	service := New(Config{Store: store, Code: "12345", Clock: func() time.Time { return time.Unix(1_700_000_000, 0) }, Rand: fixedRand})
	if err := store.SIMBindStore.SetSIMBindState(ctx, domain.SIMBindState{UserID: 7, Bound: true, Primary: true}); err != nil {
		t.Fatalf("SetSIMBindState: %v", err)
	}
	// ReportState reads GetState twice (pre-write, post-write); fail the post-write
	// read.
	store.failOnCall = store.calls + 2
	state, err := service.ReportState(ctx, 7, true)
	if err != nil {
		t.Fatalf("ReportState with failing post-read: %v", err)
	}
	if !state.Weak || !state.Bound || !state.Primary {
		t.Fatalf("state = %#v, want weak bound primary despite the read failure", state)
	}
}

// reportSimState must not report weak for an account that was never bound: the
// store's MarkSIMBindWeak is a no-op there, so the post-write read fallback cannot
// claim a weakening the store did not apply.
func TestReportStateReadFailureUnboundStaysUnweakened(t *testing.T) {
	ctx := context.Background()
	store := &countFailGetState{SIMBindStore: memory.NewSIMBindStore()}
	service := New(Config{Store: store, Code: "12345", Clock: func() time.Time { return time.Unix(1_700_000_000, 0) }, Rand: fixedRand})
	// No stored state (unbound); fail the post-write read.
	store.failOnCall = store.calls + 2
	state, err := service.ReportState(ctx, 7, true)
	if err != nil {
		t.Fatalf("ReportState with failing post-read: %v", err)
	}
	if state.Weak {
		t.Fatalf("state = %#v, want not weak for an unbound account", state)
	}
}

// Without the ProjectPrimary opt-in a bind is recorded but primary is not
// projected (the development code is not a real verification channel).
func TestConfirmWithoutProjectPrimary(t *testing.T) {
	ctx := context.Background()
	service := New(Config{Store: memory.NewSIMBindStore(), Code: "12345", Clock: func() time.Time { return time.Unix(1_700_000_000, 0) }, Rand: fixedRand})
	sent, _ := service.Request(ctx, 7)
	state, err := service.Confirm(ctx, 7, sent.PhoneCodeHash, "12345", [8]byte{1})
	if err != nil {
		t.Fatalf("Confirm: %v", err)
	}
	if !state.Bound {
		t.Fatalf("state = %#v, want bound", state)
	}
	if state.Primary || state.PrimaryAuthKey != "" {
		t.Fatalf("state = %#v, want no primary projection without the opt-in", state)
	}
}

// With ProjectPrimary, a successful outbound bind also records the binding
// session as primary.
func TestOutboundProjectPrimary(t *testing.T) {
	ctx := context.Background()
	service := New(Config{Store: memory.NewSIMBindStore(), Code: "12345", Clock: func() time.Time { return time.Unix(1_700_000_000, 0) }, Rand: fixedRand, ProjectPrimary: true})
	challenge, err := service.RequestOutbound(ctx, 9)
	if err != nil {
		t.Fatalf("RequestOutbound: %v", err)
	}
	state, err := service.ConfirmOutbound(ctx, 9, challenge.Token, [8]byte{0xAB})
	if err != nil {
		t.Fatalf("ConfirmOutbound: %v", err)
	}
	if !state.Bound || !state.Primary || state.PrimaryAuthKey == "" {
		t.Fatalf("state = %#v, want bound primary with the recorded auth key", state)
	}
}

// reportSimState weakens a bind only on an explicit sim_changed; the optional
// sim_present flag is informational and cannot weaken (its absence is
// indistinguishable from an unreported value).
func TestReportStateOnlyChangeWeakens(t *testing.T) {
	ctx := context.Background()
	service, _ := newTestService(t)
	sent, _ := service.Request(ctx, 7)
	if _, err := service.Confirm(ctx, 7, sent.PhoneCodeHash, "12345", [8]byte{1}); err != nil {
		t.Fatalf("Confirm: %v", err)
	}
	// No change reported: no weaken.
	if state, err := service.ReportState(ctx, 7, false); err != nil || state.Weak {
		t.Fatalf("no change weakened the bind: state=%#v err=%v", state, err)
	}
	// A reported change weakens.
	if state, err := service.ReportState(ctx, 7, true); err != nil || !state.Weak {
		t.Fatalf("sim_changed did not weaken: state=%#v err=%v", state, err)
	}
}

// Native SIM-bind confirmations use the same attempt cap as code/outbound
// tokens: repeated wrong nonces invalidate the challenge at the threshold.
func TestConfirmNativeLocksAfterMaxAttempts(t *testing.T) {
	ctx := context.Background()
	service, _ := newTestService(t)
	challenge, err := service.RequestNative(ctx, 7)
	if err != nil {
		t.Fatalf("RequestNative: %v", err)
	}
	status := domain.SIMBindStatus{Match: domain.SIMBindMatchMatched}
	for i := 0; i < domain.MaxSIMBindAttempts; i++ {
		if _, err := service.ConfirmNative(ctx, 7, "wrong-nonce", status, [8]byte{1}); !errors.Is(err, domain.ErrSIMBindChallengeInvalid) {
			t.Fatalf("attempt %d err = %v, want ErrSIMBindChallengeInvalid", i, err)
		}
	}
	if _, err := service.ConfirmNative(ctx, 7, challenge.Token, status, [8]byte{1}); !errors.Is(err, domain.ErrSIMBindChallengeInvalid) {
		t.Fatalf("after max attempts err = %v, want ErrSIMBindChallengeInvalid", err)
	}
}
