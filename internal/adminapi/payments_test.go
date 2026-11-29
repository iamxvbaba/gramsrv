package adminapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"go.uber.org/zap"

	"telesrv/internal/domain"
)

type fakePaymentAdmin struct {
	providers []domain.PaymentProviderInfo
	intents   []domain.PaymentIntent
	settled   int
}

func (f *fakePaymentAdmin) Providers() []domain.PaymentProviderInfo { return f.providers }
func (f *fakePaymentAdmin) PaymentIntents(context.Context, int) ([]domain.PaymentIntent, error) {
	return f.intents, nil
}
func (f *fakePaymentAdmin) ReconcileOnce(context.Context) (int, error)  { return f.settled, nil }
func (f *fakePaymentAdmin) Retry(context.Context, string) (bool, error) { return true, nil }

func TestPaymentAdminHandlers(t *testing.T) {
	s := &Server{
		payments: &fakePaymentAdmin{
			providers: []domain.PaymentProviderInfo{{ID: "cryptobot", DisplayName: "CryptoBot", Kind: "crypto", Currency: "USD"}},
			intents: []domain.PaymentIntent{{
				Token: "tok-1", FormID: 7, BuyerUserID: 9, Product: domain.PaymentProductStarsTopup,
				Provider: "cryptobot", Status: domain.PaymentIntentPaid, DisplayCurrency: "USD", DisplayAmount: 99,
				ChargeCurrency: "USD", ChargeAmount: "0.99", PaidAt: 100,
			}},
			settled: 3,
		},
		log: zap.NewNop(),
	}

	rr := httptest.NewRecorder()
	s.handlePaymentProviders(rr, httptest.NewRequest(http.MethodGet, "/v1/payments/providers", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("providers status = %d", rr.Code)
	}
	var providers map[string][]map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &providers); err != nil {
		t.Fatalf("decode providers: %v", err)
	}
	if len(providers["providers"]) != 1 || providers["providers"][0]["id"] != "cryptobot" {
		t.Fatalf("unexpected providers: %v", providers)
	}

	rr = httptest.NewRecorder()
	s.handlePaymentIntents(rr, httptest.NewRequest(http.MethodGet, "/v1/payments/intents?limit=10", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("intents status = %d", rr.Code)
	}
	var intents map[string][]map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &intents); err != nil {
		t.Fatalf("decode intents: %v", err)
	}
	if len(intents["intents"]) != 1 || intents["intents"][0]["status"] != "paid" || intents["intents"][0]["form_id"] != "7" {
		t.Fatalf("unexpected intents: %v", intents)
	}

	rr = httptest.NewRecorder()
	s.handlePaymentReconcile(rr, httptest.NewRequest(http.MethodPost, "/v1/payments/reconcile", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("reconcile status = %d", rr.Code)
	}
	var reconciled map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &reconciled); err != nil {
		t.Fatalf("decode reconcile: %v", err)
	}
	if reconciled["settled"] != float64(3) {
		t.Fatalf("unexpected reconcile result: %v", reconciled)
	}
}
