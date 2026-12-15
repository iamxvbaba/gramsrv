package botapi

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"telesrv/internal/domain"
)

type starTransactionsTestGateway struct {
	fakeBotAPIGateway
	botID int64
	txns  []domain.StarsTransaction
}

func (g *starTransactionsTestGateway) BotAPIStarTransactions(_ context.Context, botID int64, offset int64, limit int) ([]domain.StarsTransaction, error) {
	g.botID = botID
	if offset < 0 || offset >= int64(len(g.txns)) {
		return nil, nil
	}
	end := offset + int64(limit)
	if end > int64(len(g.txns)) {
		end = int64(len(g.txns))
	}
	return g.txns[offset:end], nil
}

func TestGetStarTransactionsUsesAuthenticatedBot(t *testing.T) {
	bots := &fakeBotAPIBots{profile: domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}}
	gateway := &starTransactionsTestGateway{txns: []domain.StarsTransaction{
		{ID: 11, Amount: 250, Date: 1700000000, Reason: domain.StarsReasonBotInvoice},
		{ID: 10, Amount: -50, Date: 1699999000, Reason: domain.StarsReasonBotSpend},
		{ID: 9, Amount: -250, Date: 1699998000, Reason: domain.StarsReasonBotRefund},
	}}
	h := (&handler{bots: bots, gateway: gateway}).routes()

	rec := performBotAPIRequest(t, h, bots.profile, "getStarTransactions", `{"bot_id":2002,"offset":0,"limit":2}`)
	var got struct {
		OK     bool
		Result struct {
			Transactions []struct {
				ID     string `json:"id"`
				Amount int64  `json:"amount"`
				Date   int    `json:"date"`
				Source struct {
					Type string `json:"type"`
				} `json:"source"`
			} `json:"transactions"`
		}
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusOK || !got.OK || len(got.Result.Transactions) != 2 || gateway.botID != 1001 {
		t.Fatalf("status = %d, response = %s, wallet bot = %d", rec.Code, rec.Body.String(), gateway.botID)
	}
	first := got.Result.Transactions[0]
	if first.ID != "11" || first.Amount != 250 || first.Date != 1700000000 || first.Source.Type != "invoice_payment" {
		t.Fatalf("first transaction = %+v", first)
	}
	if got.Result.Transactions[1].Source.Type != "purchase" {
		t.Fatalf("second transaction source = %+v, want purchase", got.Result.Transactions[1].Source)
	}

	rec = performBotAPIRequest(t, h, bots.profile, "getStarTransactions", `{"offset":2,"limit":100}`)
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusOK || len(got.Result.Transactions) != 1 || got.Result.Transactions[0].Amount != -250 || got.Result.Transactions[0].Source.Type != "invoice_payment" {
		t.Fatalf("refund page status = %d, response = %s", rec.Code, rec.Body.String())
	}
}
