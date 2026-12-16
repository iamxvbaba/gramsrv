package rpc

import (
	"context"
	"strings"
	"testing"

	"github.com/iamxvbaba/td/clock"
	"github.com/iamxvbaba/td/tg"
	"go.uber.org/zap/zaptest"

	appusers "telesrv/internal/app/users"
	"telesrv/internal/domain"
	"telesrv/internal/store/memory"
)

func TestHelpLongTailCompatibilityHandlers(t *testing.T) {
	ctx := context.Background()
	users := memory.NewUserStore()
	user, err := users.Create(ctx, domain.User{AccessHash: 611, Phone: "15550006101", FirstName: "HelpUser"})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	r := New(Config{}, Deps{Users: appusers.NewService(users)}, zaptest.NewLogger(t), clock.System)
	requestCtx := WithUserID(ctx, user.ID)

	cdn, err := r.onHelpGetCDNConfig(ctx)
	if err != nil || cdn == nil || len(cdn.PublicKeys) != 0 {
		t.Fatalf("cdn config = %+v err=%v, want empty public keys", cdn, err)
	}
	recent, err := r.onHelpGetRecentMeURLs(requestCtx, &tg.HelpGetRecentMeURLsRequest{Referer: "install"})
	if err != nil || recent == nil || len(recent.URLs) != 0 || len(recent.Chats) != 0 || len(recent.Users) != 0 {
		t.Fatalf("recent me urls = %+v err=%v, want empty lists", recent, err)
	}
	passport, err := r.onHelpGetPassportConfig(requestCtx, &tg.HelpGetPassportConfigRequest{Hash: 123})
	if err != nil || passport == nil || passport.CountriesLangs.Data != "{}" {
		t.Fatalf("passport config = %+v err=%v, want empty localization object", passport, err)
	}
	if ok, err := r.onHelpAcceptTermsOfService(requestCtx, &tg.HelpAcceptTermsOfServiceRequest{ID: tg.DataJSON{Data: `{"id":"v1"}`}}); err != nil || !ok {
		t.Fatalf("accept terms ok=%v err=%v, want true/nil", ok, err)
	}
	if _, err := r.onHelpAcceptTermsOfService(requestCtx, &tg.HelpAcceptTermsOfServiceRequest{ID: tg.DataJSON{Data: "{bad"}}); err == nil || !strings.Contains(err.Error(), "DATA_JSON_INVALID") {
		t.Fatalf("invalid terms json err=%v, want DATA_JSON_INVALID", err)
	}
	if ok, err := r.onHelpHidePromoData(requestCtx, &tg.HelpHidePromoDataRequest{Peer: &tg.InputPeerSelf{}}); err != nil || !ok {
		t.Fatalf("hide promo ok=%v err=%v, want true/nil", ok, err)
	}
	if _, err := r.onHelpHidePromoData(requestCtx, &tg.HelpHidePromoDataRequest{}); err == nil {
		t.Fatal("hide promo without peer must be rejected")
	}
}
