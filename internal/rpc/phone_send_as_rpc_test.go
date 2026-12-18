package rpc

import (
	"strings"
	"testing"

	"github.com/iamxvbaba/td/tg"

	"telesrv/internal/domain"
)

func TestPhoneSaveDefaultSendAsPersistsChannelDefault(t *testing.T) {
	f := newGroupCallFixture(t)
	ownerCtx := f.userCtx(f.owner, 11)
	created, err := f.router.onPhoneCreateGroupCall(ownerCtx, &tg.PhoneCreateGroupCallRequest{
		Peer:     &tg.InputPeerChannel{ChannelID: f.channel.ID, AccessHash: f.channel.AccessHash},
		RandomID: 501,
	})
	if err != nil {
		t.Fatalf("createGroupCall: %v", err)
	}
	call := findUpdate[*tg.UpdateGroupCall](t, created).Call.(*tg.GroupCall)
	inputCall := &tg.InputGroupCall{ID: call.ID, AccessHash: call.AccessHash}

	if ok, err := f.router.onPhoneSaveDefaultSendAs(ownerCtx, &tg.PhoneSaveDefaultSendAsRequest{
		Call: inputCall, SendAs: &tg.InputPeerChannel{ChannelID: f.channel.ID, AccessHash: f.channel.AccessHash},
	}); err != nil || !ok {
		t.Fatalf("save channel send-as = ok %v err %v, want true", ok, err)
	}
	view, err := f.router.deps.Channels.GetChannel(f.ctx, f.owner.ID, f.channel.ID)
	if err != nil || view.Dialog.DefaultSendAs == nil ||
		view.Dialog.DefaultSendAs.Type != domain.PeerTypeChannel ||
		view.Dialog.DefaultSendAs.ID != f.channel.ID {
		t.Fatalf("saved default send-as = %+v err=%v, want channel %d", view.Dialog.DefaultSendAs, err, f.channel.ID)
	}

	if ok, err := f.router.onPhoneSaveDefaultSendAs(f.userCtx(f.member, 12), &tg.PhoneSaveDefaultSendAsRequest{
		Call: inputCall, SendAs: &tg.InputPeerSelf{},
	}); err != nil || !ok {
		t.Fatalf("member save self send-as = ok %v err %v, want true", ok, err)
	}
	if _, err := f.router.onPhoneSaveDefaultSendAs(f.userCtx(f.member, 12), &tg.PhoneSaveDefaultSendAsRequest{
		Call: inputCall, SendAs: &tg.InputPeerChannel{ChannelID: f.channel.ID, AccessHash: f.channel.AccessHash},
	}); err == nil || !strings.Contains(err.Error(), "SEND_AS_PEER_INVALID") {
		t.Fatalf("member save channel send-as err = %v, want SEND_AS_PEER_INVALID", err)
	}
	if _, err := f.router.onPhoneSaveDefaultSendAs(f.userCtx(f.outsider, 13), &tg.PhoneSaveDefaultSendAsRequest{
		Call: inputCall, SendAs: &tg.InputPeerSelf{},
	}); err == nil || !strings.Contains(err.Error(), "GROUPCALL_FORBIDDEN") {
		t.Fatalf("outsider save default send-as err = %v, want GROUPCALL_FORBIDDEN", err)
	}

	stars, err := f.router.onPhoneGetGroupCallStars(ownerCtx, &tg.PhoneGetGroupCallStarsRequest{Call: inputCall})
	if err != nil || stars.TotalStars != 0 || stars.TopDonors == nil || len(stars.TopDonors) != 0 {
		t.Fatalf("getGroupCallStars = %+v err=%v, want empty donor list with zero total", stars, err)
	}
	if _, err := f.router.onPhoneGetGroupCallStars(f.userCtx(f.outsider, 13), &tg.PhoneGetGroupCallStarsRequest{Call: inputCall}); err == nil || !strings.Contains(err.Error(), "GROUPCALL_FORBIDDEN") {
		t.Fatalf("outsider getGroupCallStars err = %v, want GROUPCALL_FORBIDDEN", err)
	}
}
