package rpc

import (
	"context"
	"testing"

	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tgerr"

	"telesrv/internal/domain"
)

func TestEncryptedRequestsDisabledSkipsInvitationAndRejectsAccept(t *testing.T) {
	f := newEncryptedFixture(t)
	auth := &captureAuthService{authorizations: []domain.Authorization{
		{AuthKeyID: encPartAuthKey, UserID: f.participant.ID, EncryptedRequestsDisabled: true},
	}}
	f.router.deps.Auth = auth
	f.sessions.reset()

	if _, err := f.router.onMessagesRequestEncryption(f.adminCtx(), &tg.MessagesRequestEncryptionRequest{
		UserID:   &tg.InputUser{UserID: f.participant.ID, AccessHash: f.participant.AccessHash},
		GA:       dhParam(1),
		RandomID: 9911,
	}); err != nil {
		t.Fatalf("requestEncryption: %v", err)
	}
	if records := f.sessions.records(); len(records) != 0 {
		t.Fatalf("disabled participant device received secret chat pushes: %+v", records)
	}
	if _, err := f.router.onMessagesAcceptEncryption(f.participantCtx(), &tg.MessagesAcceptEncryptionRequest{
		Peer:           tg.InputEncryptedChat{ChatID: 1, AccessHash: 1},
		GB:             dhParam(2),
		KeyFingerprint: 1,
	}); err == nil || !tgerr.Is(err, "CHAT_FORBIDDEN") {
		t.Fatalf("acceptEncryption with encrypted requests disabled err = %v, want CHAT_FORBIDDEN", err)
	}
}

type phoneAuthFixture struct {
	*phoneFixture
	auth *captureAuthService
}

func newPhoneAuthFixture(t *testing.T, callRequestsDisabled bool) *phoneAuthFixture {
	t.Helper()
	f := newPhoneFixture(t, nil)
	auth := &captureAuthService{authorizations: []domain.Authorization{
		{AuthKeyID: phoneCalleeRawAuthKey, UserID: f.callee.ID, CallRequestsDisabled: callRequestsDisabled},
		{AuthKeyID: phoneOtherCalleeRawAuthKey, UserID: f.callee.ID},
	}}
	f.router.deps.Auth = auth
	return &phoneAuthFixture{phoneFixture: f, auth: auth}
}

func (f *phoneAuthFixture) callerAuthCtx() context.Context {
	return WithAuthKeyID(f.callerCtx(), phoneCallerRawAuthKey)
}

func (f *phoneAuthFixture) calleeAuthCtx() context.Context {
	return WithAuthKeyID(f.calleeCtx(), phoneCalleeRawAuthKey)
}

func TestCallRequestsDisabledSkipsRingAndBlocksAccept(t *testing.T) {
	f := newPhoneAuthFixture(t, true)
	ga, gaHash, _ := phoneTestKeys()
	res, err := f.router.onPhoneRequestCall(f.callerAuthCtx(), &tg.PhoneRequestCallRequest{
		UserID:   &tg.InputUser{UserID: f.callee.ID, AccessHash: f.callee.AccessHash},
		RandomID: 4411,
		GAHash:   gaHash,
		Protocol: phoneTestProtocol(),
	})
	if err != nil {
		t.Fatalf("requestCall: %v", err)
	}
	if records := f.sessions.records(); len(records) != 1 || records[0].rawAuthKeyID != phoneOtherCalleeRawAuthKey {
		t.Fatalf("ring pushes = %+v, want only the enabled callee device", records)
	}
	waiting, ok := res.PhoneCall.(*tg.PhoneCallWaiting)
	if !ok {
		t.Fatalf("requestCall returned %T, want PhoneCallWaiting", res.PhoneCall)
	}
	if _, err := f.router.onPhoneReceivedCall(f.calleeAuthCtx(), tg.InputPhoneCall{
		ID: waiting.ID, AccessHash: waiting.AccessHash,
	}); err == nil || !tgerr.Is(err, "USER_PRIVACY_RESTRICTED") {
		t.Fatalf("receivedCall with calls disabled err = %v, want USER_PRIVACY_RESTRICTED", err)
	}
	if _, err := f.router.onPhoneAcceptCall(f.calleeAuthCtx(), &tg.PhoneAcceptCallRequest{
		Peer:     tg.InputPhoneCall{ID: waiting.ID, AccessHash: waiting.AccessHash},
		GB:       ga,
		Protocol: phoneTestProtocol(),
	}); err == nil || !tgerr.Is(err, "USER_PRIVACY_RESTRICTED") {
		t.Fatalf("acceptCall with calls disabled err = %v, want USER_PRIVACY_RESTRICTED", err)
	}
}
