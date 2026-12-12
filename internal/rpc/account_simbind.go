package rpc

import (
	"context"
	"errors"
	"time"

	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tgerr"
	"github.com/iamxvbaba/td/tlprofile"
	"go.uber.org/zap"

	"telesrv/internal/domain"
)

// registerAccountSimBind maps the Layer 237 account SIM-bind family. It is called
// from registerLayer237. When no SIM-bind service is wired the whole family fails
// closed with SIM_BIND_UNAVAILABLE (a configuration state, not an unhandled
// method).
func (r *Router) registerAccountSimBind(d *tlprofile.Dispatcher) {
	registerRPC[*tg.AccountRequestSimBindRequest](d, tlprofile.SemanticMethodAccountRequestSimBind, func(ctx context.Context, req *tg.AccountRequestSimBindRequest) (any, error) {
		return r.onAccountRequestSimBind(ctx, req)
	})
	registerRPC[*tg.AccountConfirmSimBindRequest](d, tlprofile.SemanticMethodAccountConfirmSimBind, func(ctx context.Context, req *tg.AccountConfirmSimBindRequest) (any, error) {
		return r.onAccountConfirmSimBind(ctx, req)
	})
	registerRPC[*tg.AccountRequestSimBindOutboundRequest](d, tlprofile.SemanticMethodAccountRequestSimBindOutbound, func(ctx context.Context, req *tg.AccountRequestSimBindOutboundRequest) (any, error) {
		return r.onAccountRequestSimBindOutbound(ctx, req)
	})
	registerRPC[*tg.AccountConfirmSimBindOutboundRequest](d, tlprofile.SemanticMethodAccountConfirmSimBindOutbound, func(ctx context.Context, req *tg.AccountConfirmSimBindOutboundRequest) (any, error) {
		return r.onAccountConfirmSimBindOutbound(ctx, req)
	})
	registerRPC[*tg.AccountGetSimBindStateRequest](d, tlprofile.SemanticMethodAccountGetSimBindState, func(ctx context.Context, req *tg.AccountGetSimBindStateRequest) (any, error) {
		return r.onAccountGetSimBindState(ctx, req)
	})
	registerRPC[*tg.AccountReportSimStateRequest](d, tlprofile.SemanticMethodAccountReportSimState, func(ctx context.Context, req *tg.AccountReportSimStateRequest) (any, error) {
		return r.onAccountReportSimState(ctx, req)
	})
	registerRPC[*tg.AccountReportSimBindDiagnosticsRequest](d, tlprofile.SemanticMethodAccountReportSimBindDiagnostics, func(ctx context.Context, req *tg.AccountReportSimBindDiagnosticsRequest) (any, error) {
		return r.onAccountReportSimBindDiagnostics(ctx, req)
	})
}

// simBindUnavailableErr is the scoped error an unconfigured deployment (no
// SIM-bind service) returns for the whole family.
func simBindUnavailableErr() error {
	return tgerr.New(400, "SIM_BIND_UNAVAILABLE")
}

const (
	simBindRequestRatePrefix = "simbind:request:"
	simBindConfirmRatePrefix = "simbind:confirm:"
	simBindReportRatePrefix  = "simbind:report:"
)

// checkSIMBindRateLimit bounds challenge issuance and guesses per caller. Without
// it a caller could reset the per-challenge attempt cap indefinitely by
// re-requesting, so the deployment code would not be brute-force bounded.
func (r *Router) checkSIMBindRateLimit(ctx context.Context, prefix string, limit int, window time.Duration) error {
	if r.deps.Limiter == nil || limit <= 0 {
		return nil
	}
	subject, ok := rateLimitSubject(ctx)
	if !ok {
		return nil
	}
	allowed, retryAfter, err := r.deps.Limiter.AllowN(ctx, prefix+subject, 1, limit, window)
	if err != nil {
		return internalErr()
	}
	if allowed {
		return nil
	}
	if retryAfter <= 0 {
		retryAfter = 1
	}
	return floodWaitErr(retryAfter)
}

func (r *Router) simBindService() (SIMBindService, error) {
	if r.deps.SIMBind == nil {
		return nil, simBindUnavailableErr()
	}
	return r.deps.SIMBind, nil
}

func (r *Router) onAccountRequestSimBind(ctx context.Context, _ *tg.AccountRequestSimBindRequest) (tg.AuthSentCodeClass, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	service, err := r.simBindService()
	if err != nil {
		return nil, err
	}
	if err := r.checkSIMBindRateLimit(ctx, simBindRequestRatePrefix, 5, time.Hour); err != nil {
		return nil, err
	}
	sent, err := service.Request(ctx, userID)
	if err != nil {
		return nil, r.simBindRPCError(ctx, userID, err)
	}
	return &tg.AuthSentCode{
		Type:          &tg.AuthSentCodeTypeApp{Length: sent.Length},
		PhoneCodeHash: sent.PhoneCodeHash,
	}, nil
}

func (r *Router) onAccountConfirmSimBind(ctx context.Context, req *tg.AccountConfirmSimBindRequest) (tg.UpdatesClass, error) {
	if req == nil || req.PhoneCodeHash == "" || req.PhoneCode == "" {
		return nil, inputRequestInvalidErr()
	}
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	service, err := r.simBindService()
	if err != nil {
		return nil, err
	}
	if err := r.checkSIMBindRateLimit(ctx, simBindConfirmRatePrefix, 20, time.Hour); err != nil {
		return nil, err
	}
	authKeyID, _ := AuthKeyIDFrom(ctx)
	state, err := service.Confirm(ctx, userID, req.PhoneCodeHash, req.PhoneCode, authKeyID)
	if err != nil {
		return nil, r.simBindRPCError(ctx, userID, err)
	}
	return r.simBindUpdates(state), nil
}

func (r *Router) onAccountRequestSimBindOutbound(ctx context.Context, _ *tg.AccountRequestSimBindOutboundRequest) (*tg.AccountSimBindChallenge, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	service, err := r.simBindService()
	if err != nil {
		return nil, err
	}
	if err := r.checkSIMBindRateLimit(ctx, simBindRequestRatePrefix, 5, time.Hour); err != nil {
		return nil, err
	}
	challenge, err := service.RequestOutbound(ctx, userID)
	if err != nil {
		return nil, r.simBindRPCError(ctx, userID, err)
	}
	return &tg.AccountSimBindChallenge{
		Token:   challenge.Token,
		Expires: challenge.Expires,
		Numbers: append([]string(nil), challenge.Numbers...),
	}, nil
}

func (r *Router) onAccountConfirmSimBindOutbound(ctx context.Context, req *tg.AccountConfirmSimBindOutboundRequest) (tg.UpdatesClass, error) {
	if req == nil || req.Token == "" {
		return nil, inputRequestInvalidErr()
	}
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	service, err := r.simBindService()
	if err != nil {
		return nil, err
	}
	if err := r.checkSIMBindRateLimit(ctx, simBindConfirmRatePrefix, 20, time.Hour); err != nil {
		return nil, err
	}
	authKeyID, _ := AuthKeyIDFrom(ctx)
	state, err := service.ConfirmOutbound(ctx, userID, req.Token, authKeyID)
	if err != nil {
		return nil, r.simBindRPCError(ctx, userID, err)
	}
	return r.simBindUpdates(state), nil
}

func (r *Router) onAccountGetSimBindState(ctx context.Context, _ *tg.AccountGetSimBindStateRequest) (tg.UpdatesClass, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	service, err := r.simBindService()
	if err != nil {
		return nil, err
	}
	state, err := service.GetState(ctx, userID)
	if err != nil {
		return nil, r.simBindRPCError(ctx, userID, err)
	}
	return r.simBindUpdates(state), nil
}

func (r *Router) onAccountReportSimState(ctx context.Context, req *tg.AccountReportSimStateRequest) (tg.UpdatesClass, error) {
	if req == nil {
		return nil, inputRequestInvalidErr()
	}
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	service, err := r.simBindService()
	if err != nil {
		return nil, err
	}
	if err := r.checkSIMBindRateLimit(ctx, simBindReportRatePrefix, 60, time.Hour); err != nil {
		return nil, err
	}
	state, err := service.ReportState(ctx, userID, req.GetSimPresent(), req.Flags.Has(0), req.GetSimChanged())
	if err != nil {
		return nil, r.simBindRPCError(ctx, userID, err)
	}
	return r.simBindUpdates(state), nil
}

func (r *Router) onAccountReportSimBindDiagnostics(ctx context.Context, req *tg.AccountReportSimBindDiagnosticsRequest) (tg.UpdatesClass, error) {
	if req == nil || len(req.Events) == 0 {
		return nil, inputRequestInvalidErr()
	}
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	service, err := r.simBindService()
	if err != nil {
		return nil, err
	}
	if err := r.checkSIMBindRateLimit(ctx, simBindReportRatePrefix, 60, time.Hour); err != nil {
		return nil, err
	}
	state, err := service.ReportDiagnostics(ctx, userID, len(req.Events))
	if err != nil {
		return nil, r.simBindRPCError(ctx, userID, err)
	}
	return r.simBindUpdates(state), nil
}

func (r *Router) simBindUpdates(state domain.SIMBindState) *tg.Updates {
	return &tg.Updates{
		Updates: []tg.UpdateClass{&tg.UpdateSimBindState{State: simBindStateToTL(state)}},
		Date:    int(r.clock.Now().Unix()),
	}
}

func simBindStateToTL(state domain.SIMBindState) tg.AccountSimBindState {
	out := tg.AccountSimBindState{}
	out.SetBound(state.Bound)
	out.SetPrimary(state.Primary)
	out.SetWeak(state.Weak)
	out.SetRequired(state.Required)
	out.SetRestricted(state.Restricted)
	if state.UntilDate != 0 {
		out.SetUntilDate(state.UntilDate)
	}
	return out
}

func (r *Router) simBindRPCError(ctx context.Context, userID int64, err error) error {
	switch {
	case errors.Is(err, domain.ErrSIMBindStateInvalid):
		return inputRequestInvalidErr()
	case errors.Is(err, domain.ErrSIMBindChallengeInvalid):
		return tgerr.New(400, "SIM_BIND_CHALLENGE_INVALID")
	case errors.Is(err, domain.ErrSIMBindCodeInvalid), errors.Is(err, domain.ErrPhoneCodeInvalid):
		return phoneCodeInvalidErr()
	}
	// A store/backend failure must be observable, not an unexplained INTERNAL.
	r.log.Warn("sim bind request failed", zap.Int64("user_id", userID), zap.Error(err))
	return internalErr()
}
