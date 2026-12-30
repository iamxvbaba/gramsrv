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

// registerAccountSimBindNative maps the Layer 239 native SIM-status methods. It
// is called from registerLayer239; the same SIM-bind service and fail-closed
// SIM_BIND_UNAVAILABLE behavior apply.
func (r *Router) registerAccountSimBindNative(d *tlprofile.Dispatcher) {
	registerRPC[*tg.AccountRequestSimBindNativeRequest](d, tlprofile.SemanticMethodAccountRequestSimBindNative, func(ctx context.Context, req *tg.AccountRequestSimBindNativeRequest) (any, error) {
		return r.onAccountRequestSimBindNative(ctx, req)
	})
	registerRPC[*tg.AccountConfirmSimBindNativeRequest](d, tlprofile.SemanticMethodAccountConfirmSimBindNative, func(ctx context.Context, req *tg.AccountConfirmSimBindNativeRequest) (any, error) {
		return r.onAccountConfirmSimBindNative(ctx, req)
	})
	registerRPC[*tg.AccountReportSimStatusRequest](d, tlprofile.SemanticMethodAccountReportSimStatus, func(ctx context.Context, req *tg.AccountReportSimStatusRequest) (any, error) {
		return r.onAccountReportSimStatus(ctx, req)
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
	var status *domain.SIMBindStatus
	if input, ok := req.GetStatus(); ok {
		converted, convErr := domainSIMBindStatusFromInput(input)
		if convErr != nil {
			return nil, convErr
		}
		status = &converted
	}
	authKeyID, _ := AuthKeyIDFrom(ctx)
	state, err := service.ConfirmWithStatus(ctx, userID, req.PhoneCodeHash, req.PhoneCode, status, authKeyID)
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
	state, err := service.ReportState(ctx, userID, req.GetSimChanged())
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

func (r *Router) onAccountRequestSimBindNative(ctx context.Context, _ *tg.AccountRequestSimBindNativeRequest) (*tg.AccountSimBindNonce, error) {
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
	challenge, err := service.RequestNative(ctx, userID)
	if err != nil {
		return nil, r.simBindRPCError(ctx, userID, err)
	}
	return &tg.AccountSimBindNonce{Nonce: challenge.Token, Expires: challenge.Expires}, nil
}

func (r *Router) onAccountConfirmSimBindNative(ctx context.Context, req *tg.AccountConfirmSimBindNativeRequest) (tg.UpdatesClass, error) {
	if req == nil || req.Nonce == "" {
		return nil, inputRequestInvalidErr()
	}
	status, err := domainSIMBindStatusFromInput(req.Status)
	if err != nil {
		return nil, err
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
	state, err := service.ConfirmNative(ctx, userID, req.Nonce, status, authKeyID)
	if err != nil {
		return nil, r.simBindRPCError(ctx, userID, err)
	}
	return r.simBindUpdates(state), nil
}

func (r *Router) onAccountReportSimStatus(ctx context.Context, req *tg.AccountReportSimStatusRequest) (tg.UpdatesClass, error) {
	if req == nil {
		return nil, inputRequestInvalidErr()
	}
	status, err := domainSIMBindStatusFromInput(req.Status)
	if err != nil {
		return nil, err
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
	state, err := service.ReportStatus(ctx, userID, status)
	if err != nil {
		return nil, r.simBindRPCError(ctx, userID, err)
	}
	return r.simBindUpdates(state), nil
}

// domainSIMBindStatusFromInput converts and bounds inputSimStatus (Layer 239).
func domainSIMBindStatusFromInput(input tg.InputSimStatus) (domain.SIMBindStatus, error) {
	status := domain.SIMBindStatus{
		Fresh:              input.Fresh,
		Ambiguous:          input.Ambiguous,
		PermissionPrompted: input.PermissionPrompted,
		Trigger:            input.Trigger,
		Seq:                input.Seq,
		CheckDate:          input.CheckDate,
		Slots:              len(input.Slots),
	}
	if input.CheckDate < 0 || input.Seq < 0 || len(input.Trigger) > 128 || len(input.Slots) > domain.MaxSIMBindStatusSlots {
		return domain.SIMBindStatus{}, inputRequestInvalidErr()
	}
	switch value := input.Status.(type) {
	case *tg.SimMatchStatusMatched:
		status.Match = domain.SIMBindMatchMatched
	case *tg.SimMatchStatusNoNumberOnSim:
		status.Match = domain.SIMBindMatchNoNumberOnSim
	case *tg.SimMatchStatusNoPermission:
		status.Match = domain.SIMBindMatchNoPermission
	case *tg.SimMatchStatusNumberMismatch:
		status.Match = domain.SIMBindMatchNumberMismatch
	case *tg.SimMatchStatusSimMissing:
		status.Match = domain.SIMBindMatchSimMissing
	case *tg.SimMatchStatusUnsupported:
		status.Match = domain.SIMBindMatchUnsupported
	default:
		_ = value
		return domain.SIMBindStatus{}, inputRequestInvalidErr()
	}
	if id, ok := input.GetMatchedSubscriptionID(); ok {
		if id < 0 {
			return domain.SIMBindStatus{}, inputRequestInvalidErr()
		}
		status.MatchedSubscriptionID = id
	}
	if count, ok := input.GetActiveSubscriptionCount(); ok {
		if count < 0 || count > 64 {
			return domain.SIMBindStatus{}, inputRequestInvalidErr()
		}
		status.ActiveSubscription = count
	}
	for _, slot := range input.Slots {
		if slot.SlotIndex < 0 || slot.SlotIndex > 64 {
			return domain.SIMBindStatus{}, inputRequestInvalidErr()
		}
		if state, ok := slot.GetSimState(); ok && (state < 0 || state > 64) {
			return domain.SIMBindStatus{}, inputRequestInvalidErr()
		}
		if subscription, ok := slot.GetSubscriptionID(); ok && subscription < 0 {
			return domain.SIMBindStatus{}, inputRequestInvalidErr()
		}
		if mcc, ok := slot.GetHomeMccMnc(); ok && len(mcc) > 32 {
			return domain.SIMBindStatus{}, inputRequestInvalidErr()
		}
		if carrier, ok := slot.GetCarrier(); ok && len(carrier) > 64 {
			return domain.SIMBindStatus{}, inputRequestInvalidErr()
		}
	}
	if env, ok := input.GetEnv(); ok {
		if mcc, ok := env.GetNetworkMccMnc(); ok && len(mcc) > 32 {
			return domain.SIMBindStatus{}, inputRequestInvalidErr()
		}
	}
	if value, ok := input.GetIosAuthStatus(); ok && len(value) > 128 {
		return domain.SIMBindStatus{}, inputRequestInvalidErr()
	}
	if value, ok := input.GetIosHint(); ok && len(value) > 256 {
		return domain.SIMBindStatus{}, inputRequestInvalidErr()
	}
	return status, nil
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
	if state.Limited {
		out.SetLimited(true)
	}
	if state.UntilDate != 0 {
		out.SetUntilDate(state.UntilDate)
	}
	if state.NextCheck != 0 {
		out.SetNextCheck(state.NextCheck)
	}
	if state.LastSeq != 0 {
		out.SetLastSeq(state.LastSeq)
	}
	switch state.Prompt {
	case domain.SIMBindPromptBind:
		out.SetPrompt(&tg.SimBindPromptBind{})
	case domain.SIMBindPromptPermission:
		out.SetPrompt(&tg.SimBindPromptPermission{})
	case domain.SIMBindPromptWarning:
		out.SetPrompt(&tg.SimBindPromptWarning{})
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
