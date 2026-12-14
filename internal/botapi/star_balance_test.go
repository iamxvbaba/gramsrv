package botapi

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"telesrv/internal/domain"
)

type starBalanceTestGateway struct {
	fakeBotAPIGateway
	botID int64
}

func (g *starBalanceTestGateway) BotAPIStarBalance(_ context.Context, botID int64) (int64, error) {
	g.botID = botID
	return 125, nil
}

func TestGetMyStarBalanceUsesAuthenticatedBot(t *testing.T) {
	bots := &fakeBotAPIBots{profile: domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}}
	gateway := &starBalanceTestGateway{}
	h := (&handler{bots: bots, gateway: gateway}).routes()
	rec := performBotAPIRequest(t, h, bots.profile, "getMyStarBalance", `{"bot_id":2002}`)
	var got struct {
		OK     bool
		Result struct {
			Amount int64
		}
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusOK || !got.OK || got.Result.Amount != 125 || gateway.botID != 1001 {
		t.Fatalf("status = %d, response = %s, wallet bot = %d", rec.Code, rec.Body.String(), gateway.botID)
	}
}
