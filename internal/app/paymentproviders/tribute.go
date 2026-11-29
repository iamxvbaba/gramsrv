package paymentproviders

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

// Tribute has no create API: the checkout is a pre-built donate link the buyer
// opens, and the callback is HMAC-SHA256 signed in the trbt-signature header.
type Tribute struct {
	donateLink string
	apiKey     string
}

func (p *Tribute) ID() string          { return "tribute" }
func (p *Tribute) DisplayName() string { return "Tribute" }
func (p *Tribute) Kind() Kind          { return KindFiat }
func (p *Tribute) Currency() string    { return "RUB" }

func (p *Tribute) Create(_ context.Context, req ChargeRequest) (Charge, error) {
	if p.donateLink == "" {
		return Charge{}, fmt.Errorf("tribute: donate link is not configured")
	}
	separator := "?"
	if strings.Contains(p.donateLink, "?") {
		separator = "&"
	}
	payURL := p.donateLink + separator + "user_id=" + strconv.FormatInt(req.BuyerUserID, 10)
	return Charge{ProviderPaymentID: req.OrderID, PayURL: payURL}, nil
}

func (p *Tribute) VerifyCallback(header http.Header, body []byte) (Callback, error) {
	signature := header.Get("trbt-signature")
	if signature == "" {
		return Callback{}, fmt.Errorf("tribute: missing signature")
	}
	mac := hmac.New(sha256.New, []byte(p.apiKey))
	mac.Write(body)
	if !hmac.Equal([]byte(hex.EncodeToString(mac.Sum(nil))), []byte(strings.ToLower(signature))) {
		return Callback{}, fmt.Errorf("tribute: invalid signature")
	}
	var envelope struct {
		Name    string          `json:"name"`
		Payload json.RawMessage `json:"payload"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil || envelope.Name == "" {
		// Flat body: treat the whole document as the payload.
		envelope.Payload = body
	}
	var payload struct {
		ID             string      `json:"id"`
		PaymentID      string      `json:"payment_id"`
		Status         string      `json:"status"`
		TelegramUserID int64       `json:"telegram_user_id"`
		Amount         json.Number `json:"amount"`
	}
	_ = json.Unmarshal(envelope.Payload, &payload)
	paid := envelope.Name == "new_donation" || envelope.Name == "recurrent_donation" || payload.Status == "paid"
	id := firstNonEmpty(payload.PaymentID, payload.ID)
	if id == "" {
		id = fmt.Sprintf("tribute_%d_%s", payload.TelegramUserID, envelope.Name)
	}
	return Callback{
		ProviderPaymentID: id, Status: firstNonEmpty(envelope.Name, payload.Status), Paid: paid,
		Amount: formatMinor("RUB", asInt64(payload.Amount)), Currency: "RUB",
	}, nil
}
