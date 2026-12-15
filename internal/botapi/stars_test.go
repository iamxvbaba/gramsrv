package botapi

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"telesrv/internal/domain"
)

type fakeStarsGateway struct {
	*fakeBotAPIGateway

	txns       []domain.StarsTransaction
	readerBot  int64
	linkURL    string
	linkAmount int64
	linkTitle  string
}

func (f *fakeStarsGateway) BotAPIStarTransactions(_ context.Context, botID int64, offset int64, limit int) ([]domain.StarsTransaction, error) {
	f.readerBot = botID
	if offset < 0 || offset >= int64(len(f.txns)) {
		return nil, nil
	}
	end := offset + int64(limit)
	if end > int64(len(f.txns)) {
		end = int64(len(f.txns))
	}
	return f.txns[offset:end], nil
}

func (f *fakeStarsGateway) BotAPICreateInvoiceLink(_ context.Context, _ int64, title, _, _ string, amount int64) (string, error) {
	f.linkTitle, f.linkAmount = title, amount
	return f.linkURL, nil
}

func newStarsHandler(gateway *fakeStarsGateway) http.Handler {
	bots := &fakeBotAPIBots{profile: domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}}
	return (&handler{bots: bots, gateway: gateway}).routes()
}

func TestGetStarTransactionsUsesAuthenticatedBot(t *testing.T) {
	gateway := &fakeStarsGateway{
		fakeBotAPIGateway: &fakeBotAPIGateway{},
		txns: []domain.StarsTransaction{
			{ID: 11, Amount: 250, Date: 1700000000, Reason: domain.StarsReasonBotInvoice},
			{ID: 10, Amount: -50, Date: 1699999000, Reason: domain.StarsReasonBotSpend},
			{ID: 9, Amount: -250, Date: 1699998000, Reason: domain.StarsReasonBotRefund},
		},
	}
	h := newStarsHandler(gateway)
	rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "getStarTransactions", `{"bot_id":2002,"offset":0,"limit":2}`)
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
	if rec.Code != http.StatusOK || !got.OK || len(got.Result.Transactions) != 2 || gateway.readerBot != 1001 {
		t.Fatalf("status = %d, response = %s, wallet bot = %d", rec.Code, rec.Body.String(), gateway.readerBot)
	}
	first := got.Result.Transactions[0]
	if first.ID != "11" || first.Amount != 250 || first.Date != 1700000000 || first.Source.Type != "invoice_payment" {
		t.Fatalf("first transaction = %+v", first)
	}
	if got.Result.Transactions[1].Source.Type != "purchase" {
		t.Fatalf("second transaction source = %+v, want purchase", got.Result.Transactions[1].Source)
	}
	rec = performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "getStarTransactions", `{"offset":2,"limit":100}`)
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusOK || len(got.Result.Transactions) != 1 || got.Result.Transactions[0].Amount != -250 || got.Result.Transactions[0].Source.Type != "invoice_payment" {
		t.Fatalf("refund page status = %d, response = %s", rec.Code, rec.Body.String())
	}
}

func TestGetStarTransactionsRejectsNegativeOffset(t *testing.T) {
	gateway := &fakeStarsGateway{fakeBotAPIGateway: &fakeBotAPIGateway{}}
	h := newStarsHandler(gateway)
	rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "getStarTransactions", `{"offset":-1}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestCreateInvoiceLink(t *testing.T) {
	gateway := &fakeStarsGateway{fakeBotAPIGateway: &fakeBotAPIGateway{}, linkURL: "https://t.me/$abc"}
	h := newStarsHandler(gateway)
	rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "createInvoiceLink", `{"title":"T","description":"D","payload":"p","currency":"XTR","prices":[{"label":"T","amount":50}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if gateway.linkAmount != 50 || gateway.linkTitle != "T" {
		t.Fatalf("amount=%d title=%q", gateway.linkAmount, gateway.linkTitle)
	}
}

func TestCreateInvoiceLinkRejectsNonStarsCurrency(t *testing.T) {
	gateway := &fakeStarsGateway{fakeBotAPIGateway: &fakeBotAPIGateway{}}
	h := newStarsHandler(gateway)
	rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "createInvoiceLink", `{"title":"T","currency":"USD","prices":[{"label":"T","amount":50}]}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}
