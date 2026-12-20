package paymentproviders

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// Pal24 (PayPalych) is a RUB acquirer. Bills are created with a bearer token and
// the callback is signed MD5 over "{OutSum}:{InvId}:{token}" (uppercase hex).
type Pal24 struct {
	apiToken, shopID, baseURL, signatureToken string
	client                                    *http.Client
}

func (p *Pal24) ID() string          { return "pal24" }
func (p *Pal24) DisplayName() string { return "Pal24" }
func (p *Pal24) Kind() Kind          { return KindFiat }
func (p *Pal24) Currency() string    { return "RUB" }

func (p *Pal24) Create(ctx context.Context, req ChargeRequest) (Charge, error) {
	body := map[string]any{
		"amount":      req.Amount,
		"shop_id":     p.shopID,
		"currency_in": "RUB",
		"type":        "normal",
		"order_id":    req.OrderID,
		"description": req.Description,
		"custom":      map[string]any{"token": req.Token},
	}
	status, raw, err := requestJSON(ctx, p.client, http.MethodPost, p.baseURL+"bill/create", headerBearer(p.apiToken), body)
	if err != nil {
		return Charge{}, fmt.Errorf("pal24: create: %w", err)
	}
	if status != http.StatusOK && status != http.StatusCreated {
		return Charge{}, fmt.Errorf("pal24: %s", statusSnippet(status, raw))
	}
	var parsed struct {
		BillID      string `json:"bill_id"`
		TransferURL string `json:"transfer_url"`
		SBPURL      string `json:"sbp_url"`
		LinkURL     string `json:"link_url"`
		PaymentURL  string `json:"payment_url"`
		URL         string `json:"url"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return Charge{}, fmt.Errorf("pal24: decode: %w", err)
	}
	payURL := firstNonEmpty(parsed.TransferURL, parsed.SBPURL, parsed.LinkURL, parsed.PaymentURL, parsed.URL)
	if payURL == "" {
		return Charge{}, fmt.Errorf("pal24: no pay url: %s", snippet(raw))
	}
	// The callback identifies the payment by InvId (= our order id).
	return Charge{ProviderPaymentID: req.OrderID, PayURL: payURL}, nil
}

func (p *Pal24) VerifyCallback(_ http.Header, body []byte) (Callback, error) {
	fields := parseCallbackFields(body)
	outSum := firstNonEmpty(fields["OutSum"], fields["out_sum"])
	invID := firstNonEmpty(fields["InvId"], fields["inv_id"])
	signature := firstNonEmpty(fields["SignatureValue"], fields["signature_value"])
	if outSum == "" || invID == "" || signature == "" {
		return Callback{}, fmt.Errorf("pal24: missing required callback fields")
	}
	token := firstNonEmpty(p.signatureToken, p.apiToken)
	if !constantTimeEqualFold(md5HexUpper(outSum+":"+invID+":"+token), signature) {
		return Callback{}, fmt.Errorf("pal24: invalid signature")
	}
	status := strings.ToUpper(fields["Status"])
	paid := status == "PAID" || status == "SUCCESS" || status == "OVERPAID"
	return Callback{ProviderPaymentID: invID, Status: status, Paid: paid, Amount: outSum, Currency: "RUB"}, nil
}

// parseCallbackFields accepts either JSON or form-urlencoded callback bodies.
func parseCallbackFields(body []byte) map[string]string {
	fields := map[string]string{}
	var asJSON map[string]any
	if err := json.Unmarshal(body, &asJSON); err == nil {
		for key, value := range asJSON {
			fields[key] = anyString(value)
		}
		return fields
	}
	if values, err := url.ParseQuery(string(body)); err == nil {
		for key, list := range values {
			if len(list) > 0 {
				fields[key] = list[0]
			}
		}
	}
	return fields
}
