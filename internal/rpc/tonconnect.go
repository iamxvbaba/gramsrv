package rpc

import (
	"context"
	"errors"

	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tgerr"

	"telesrv/internal/domain"
)

// TonConnectService is the TON Connect wallet backend. It is optional: when the
// dependency is nil the read-only methods keep honest empty answers and the
// stateful ones refuse, so an unconfigured deployment behaves as before.
type TonConnectService interface {
	CreateSession(ctx context.Context, userID int64, dappClientID, manifestURL string) (domain.TonConnectSession, error)
	Sessions(ctx context.Context, userID int64) ([]domain.TonConnectSession, error)
	NextEventID(ctx context.Context, userID, sessionID int64) (int64, error)
	Pending(ctx context.Context, userID, sessionID int64, dappClientID string) (domain.TonConnectSession, []domain.TonConnectRequest, error)
	RegisterKey(ctx context.Context, userID, sessionID int64, clientID string) (domain.TonConnectSession, error)
	SubmitConnectResult(ctx context.Context, userID, sessionID int64, challengeAnswer, body []byte, traceID string, failed bool) (domain.TonConnectSession, error)
	ClaimRequest(ctx context.Context, userID, sessionID int64, msgID int, appRequestID string, answer []byte, declined bool) (domain.TonConnectRequest, error)
	SubmitResponse(ctx context.Context, userID, sessionID int64, msgID int, body []byte, traceID string) (domain.TonConnectRequest, error)
	CloseSession(ctx context.Context, userID, sessionID int64, body []byte) (domain.TonConnectSession, error)
	// VerifyOAuth authenticates a TON Connect login by re-verifying the wallet's
	// proof over the session challenge, returning the connected session.
	VerifyOAuth(ctx context.Context, userID, sessionID int64, proofTimestamp int, proofSignature []byte) (domain.TonConnectSession, error)
}

func tgTonConnectManifest(m domain.TonConnectManifest) tg.TonConnectManifest {
	return tg.TonConnectManifest{URL: m.URL, Name: m.Name}
}

func tgTonConnectSession(s domain.TonConnectSession) tg.TonConnectSession {
	out := tg.TonConnectSession{
		ID:           s.ID,
		DappClientID: s.DappClientID,
		Nonce:        s.Nonce,
		Date:         int(s.Date.Unix()),
	}
	if s.Pending {
		out.SetPending(true)
	}
	if s.Closing {
		out.SetClosing(true)
	}
	if s.Closed {
		out.SetClosed(true)
	}
	if s.ClientID != "" {
		out.SetClientID(s.ClientID)
	}
	if s.Manifest.Name != "" || s.Manifest.URL != "" {
		out.SetManifest(tgTonConnectManifest(s.Manifest))
	}
	if s.ManifestError != 0 {
		out.SetManifestError(s.ManifestError)
	}
	return out
}

func tgTonConnectRequest(rq domain.TonConnectRequest) tg.TonConnectRequest {
	expires := 0
	if !rq.Expires.IsZero() {
		expires = int(rq.Expires.Unix())
	}
	out := tg.TonConnectRequest{
		SessionID: rq.SessionID,
		MsgID:     rq.MsgID,
		Body:      rq.Body,
		Expires:   expires,
	}
	if rq.Topic != "" {
		out.SetTopic(rq.Topic)
	}
	if rq.TraceID != "" {
		out.SetTraceID(rq.TraceID)
	}
	return out
}

func tonConnectErr(err error) error {
	switch {
	case errors.Is(err, domain.ErrTonConnectSessionNotFound):
		return tgerr.New(400, "TON_CONNECT_SESSION_NOT_FOUND")
	case errors.Is(err, domain.ErrTonConnectRequestNotFound):
		return tgerr.New(400, "TON_CONNECT_REQUEST_NOT_FOUND")
	case errors.Is(err, domain.ErrTonConnectChallengeInvalid):
		return tgerr.New(400, "TON_CONNECT_CHALLENGE_INVALID")
	case errors.Is(err, domain.ErrTonConnectManifestInvalid), errors.Is(err, domain.ErrTonConnectInputInvalid):
		return inputRequestInvalidErr()
	case errors.Is(err, domain.ErrTonConnectClosed):
		return tgerr.New(400, "TON_CONNECT_SESSION_CLOSED")
	}
	return internalErr()
}

func (r *Router) onTonConnectSessions(ctx context.Context) (any, error) {
	uid, _, err := r.walletCaller(ctx, "tonconnect-sessions", 30)
	if err != nil {
		return nil, err
	}
	if r.deps.TonConnect == nil {
		return &tg.WalletTonConnectSessions{Sessions: []tg.TonConnectSession{}}, nil
	}
	sessions, err := r.deps.TonConnect.Sessions(ctx, uid)
	if err != nil {
		return nil, tonConnectErr(err)
	}
	out := make([]tg.TonConnectSession, 0, len(sessions))
	for _, session := range sessions {
		out = append(out, tgTonConnectSession(session))
	}
	return &tg.WalletTonConnectSessions{Sessions: out}, nil
}

func (r *Router) onTonConnectNextEventID(ctx context.Context, req *tg.WalletTonConnectNextEventIDRequest) (any, error) {
	uid, _, err := r.walletCaller(ctx, "tonconnect-events", 30)
	if err != nil {
		return nil, err
	}
	if r.deps.TonConnect == nil {
		return &tg.TonConnectNextEventID{EventID: 0}, nil
	}
	eventID, err := r.deps.TonConnect.NextEventID(ctx, uid, req.SessionID)
	if err != nil {
		return nil, tonConnectErr(err)
	}
	return &tg.TonConnectNextEventID{EventID: eventID}, nil
}

func (r *Router) onTonConnectGetPending(ctx context.Context, req *tg.WalletTonConnectGetPendingRequest) (any, error) {
	uid, _, err := r.walletCaller(ctx, "tonconnect-pending", 30)
	if err != nil {
		return nil, err
	}
	if r.deps.TonConnect == nil {
		return nil, r.walletCapabilityUnsupported(ctx, "tonconnect-pending", 30)
	}
	sessionID := int64(0)
	if v, ok := req.GetSessionID(); ok {
		sessionID = v
	}
	dappClientID := ""
	if v, ok := req.GetDappClientID(); ok {
		dappClientID = v
	}
	session, requests, err := r.deps.TonConnect.Pending(ctx, uid, sessionID, dappClientID)
	if err != nil {
		return nil, tonConnectErr(err)
	}
	out := &tg.WalletTonConnectPending{Session: tgTonConnectSession(session), Requests: make([]tg.TonConnectRequest, 0, len(requests))}
	for _, request := range requests {
		out.Requests = append(out.Requests, tgTonConnectRequest(request))
	}
	return out, nil
}

func (r *Router) onTonConnectCreateSession(ctx context.Context, req *tg.WalletTonConnectCreateSessionRequest) (any, error) {
	uid, _, err := r.walletCaller(ctx, "tonconnect-create", 5)
	if err != nil {
		return nil, err
	}
	if r.deps.TonConnect == nil {
		return nil, r.walletCapabilityUnsupported(ctx, "tonconnect-create", 5)
	}
	session, err := r.deps.TonConnect.CreateSession(ctx, uid, req.DappClientID, req.ManifestURL)
	if err != nil {
		return nil, tonConnectErr(err)
	}
	out := tgTonConnectSession(session)
	return &out, nil
}

func (r *Router) onTonConnectRegisterKey(ctx context.Context, req *tg.WalletTonConnectRegisterKeyRequest) (any, error) {
	uid, _, err := r.walletCaller(ctx, "tonconnect-register", 5)
	if err != nil {
		return nil, err
	}
	if r.deps.TonConnect == nil {
		return nil, r.walletCapabilityUnsupported(ctx, "tonconnect-register", 5)
	}
	session, err := r.deps.TonConnect.RegisterKey(ctx, uid, req.SessionID, req.ClientID)
	if err != nil {
		return nil, tonConnectErr(err)
	}
	eventID, err := r.deps.TonConnect.NextEventID(ctx, uid, session.ID)
	if err != nil {
		return nil, tonConnectErr(err)
	}
	return &tg.WalletTonConnectChallenge{Challenge: session.Challenge, EventID: eventID}, nil
}

func (r *Router) onTonConnectSubmitConnectResult(ctx context.Context, req *tg.WalletTonConnectSubmitConnectResultRequest) (any, error) {
	uid, _, err := r.walletCaller(ctx, "tonconnect-connect-result", 5)
	if err != nil {
		return nil, err
	}
	if r.deps.TonConnect == nil {
		return nil, r.walletCapabilityUnsupported(ctx, "tonconnect-connect-result", 5)
	}
	failed := req.GetError()
	traceID := ""
	if v, ok := req.GetTraceID(); ok {
		traceID = v
	}
	if _, err := r.deps.TonConnect.SubmitConnectResult(ctx, uid, req.SessionID, req.ChallengeAnswer, req.Body, traceID, failed); err != nil {
		return nil, tonConnectErr(err)
	}
	return true, nil
}

func (r *Router) onTonConnectClaimRequest(ctx context.Context, req *tg.WalletTonConnectClaimRequestRequest) (any, error) {
	uid, _, err := r.walletCaller(ctx, "tonconnect-claim", 10)
	if err != nil {
		return nil, err
	}
	if r.deps.TonConnect == nil {
		return nil, r.walletCapabilityUnsupported(ctx, "tonconnect-claim", 10)
	}
	declined := req.GetDeclined()
	var answer []byte
	if v, ok := req.GetChallengeAnswer(); ok {
		answer = v
	}
	if _, err := r.deps.TonConnect.ClaimRequest(ctx, uid, req.SessionID, req.MsgID, req.AppRequestID, answer, declined); err != nil {
		return nil, tonConnectErr(err)
	}
	return true, nil
}

func (r *Router) onTonConnectSubmitResponse(ctx context.Context, req *tg.WalletTonConnectSubmitResponseRequest) (any, error) {
	uid, _, err := r.walletCaller(ctx, "tonconnect-response", 10)
	if err != nil {
		return nil, err
	}
	if r.deps.TonConnect == nil {
		return nil, r.walletCapabilityUnsupported(ctx, "tonconnect-response", 10)
	}
	traceID := ""
	if v, ok := req.GetTraceID(); ok {
		traceID = v
	}
	if _, err := r.deps.TonConnect.SubmitResponse(ctx, uid, req.SessionID, req.MsgID, req.Body, traceID); err != nil {
		return nil, tonConnectErr(err)
	}
	return true, nil
}

func (r *Router) onTonConnectCloseSession(ctx context.Context, req *tg.WalletTonConnectCloseSessionRequest) (any, error) {
	uid, _, err := r.walletCaller(ctx, "tonconnect-close", 10)
	if err != nil {
		return nil, err
	}
	if r.deps.TonConnect == nil {
		return nil, r.walletCapabilityUnsupported(ctx, "tonconnect-close", 10)
	}
	var body []byte
	if v, ok := req.GetBody(); ok {
		body = v
	}
	if _, err := r.deps.TonConnect.CloseSession(ctx, uid, req.SessionID, body); err != nil {
		return nil, tonConnectErr(err)
	}
	return true, nil
}
