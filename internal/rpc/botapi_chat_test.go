package rpc

import (
	"testing"

	"telesrv/internal/domain"
)

func TestBotAPIChatErrorMapping(t *testing.T) {
	cases := []struct {
		in   error
		want string
	}{
		{domain.ErrChannelAdminRequired, "CHAT_ADMIN_REQUIRED"},
		{domain.ErrChannelWriteForbidden, "CHAT_WRITE_FORBIDDEN"},
		{domain.ErrUserNotParticipant, "USER_NOT_PARTICIPANT"},
		{domain.ErrChannelPrivate, "CHAT_ID_INVALID"},
		{domain.ErrChannelInvalid, "CHAT_ID_INVALID"},
		{domain.ErrChannelTitleInvalid, "CHAT_TITLE_INVALID"},
		{domain.ErrChannelUserCreator, "USER_ID_INVALID"},
	}
	for _, tc := range cases {
		if got := botAPIChatError(tc.in); got == nil || got.Error() != tc.want {
			t.Errorf("botAPIChatError(%v) = %v, want %s", tc.in, got, tc.want)
		}
	}
	if got := botAPIChatError(nil); got != nil {
		t.Errorf("botAPIChatError(nil) = %v, want nil", got)
	}
}

func TestBotAPIChannelPeerFromChatID(t *testing.T) {
	if id, ok := botAPIRequireChannelPeer(-1000000000055); !ok || id != 55 {
		t.Fatalf("channel chat id: id=%d ok=%v", id, ok)
	}
	if _, ok := botAPIRequireChannelPeer(7); ok {
		t.Fatal("private chat id must not resolve to a channel")
	}
	if _, ok := botAPIRequireChannelPeer(-12345); ok {
		t.Fatal("basic group chat id must not resolve to a channel")
	}
}
