package paymentproviders

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// CryptoBot is the Crypto Pay API (pay.crypt.bot). Invoices are denominated in
// USD and settled to a chosen crypto asset; the callback is signed with
// HMAC-SHA256 over the raw body using the SHA-256 digest of the API token.
type CryptoBot struct {
	token        string
	baseURL      string
	assets       []string
	expiresHours int
	client       *http.Client
}

// CryptoBotConfig configures a CryptoBot provider.
type CryptoBotConfig struct {
	Token        string
	BaseURL      string
	Testnet      bool
	Assets       []string
	ExpiresHours int
	HTTPClient   *http.Client
}

// NewCryptoBot builds a CryptoBot provider.
func NewCryptoBot(cfg CryptoBotConfig) *CryptoBot {
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		if cfg.Testnet {
			base = "https://testnet-pay.crypt.bot"
		} else {
			base = "https://pay.crypt.bot"
		}
	}
	assets := cfg.Assets
	if len(assets) == 0 {
		assets = []string{"USDT", "TON", "BTC", "ETH"}
	}
	hours := cfg.ExpiresHours
	if hours <= 0 {
		hours = 24
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	return &CryptoBot{token: cfg.Token, baseURL: base, assets: assets, expiresHours: hours, client: client}
}

func (c *CryptoBot) ID() string          { return "cryptobot" }
func (c *CryptoBot) DisplayName() string { return "CryptoBot" }
func (c *CryptoBot) Kind() Kind          { return KindCrypto }
func (c *CryptoBot) Currency() string    { return "USD" }

func (c *CryptoBot) asset() string {
	if len(c.assets) == 0 {
		return "USDT"
	}
	return c.assets[0]
}

func (c *CryptoBot) Create(ctx context.Context, req ChargeRequest) (Charge, error) {
	body := map[string]any{
		"currency_type": "crypto",
		"asset":         c.asset(),
		"amount":        req.Amount,
		"expires_in":    c.expiresHours * 3600,
	}
	if req.Description != "" {
		body["description"] = req.Description
	}
	if req.Token != "" {
		body["payload"] = req.Token
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return Charge{}, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/api/createInvoice", bytes.NewReader(raw))
	if err != nil {
		return Charge{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Crypto-Pay-API-Token", c.token)
	resp, err := c.client.Do(httpReq)
	if err != nil {
		return Charge{}, fmt.Errorf("cryptobot: createInvoice: %w", err)
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return Charge{}, fmt.Errorf("cryptobot: read response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return Charge{}, fmt.Errorf("cryptobot: createInvoice status %d: %s", resp.StatusCode, snippet(respBody))
	}
	var parsed struct {
		OK     bool `json:"ok"`
		Result struct {
			InvoiceID      json.Number `json:"invoice_id"`
			BotInvoiceURL  string      `json:"bot_invoice_url"`
			MiniAppURL     string      `json:"mini_app_invoice_url"`
			WebAppURL      string      `json:"web_app_invoice_url"`
			ExpirationDate int64       `json:"expiration_date"`
		} `json:"result"`
	}
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return Charge{}, fmt.Errorf("cryptobot: decode response: %w", err)
	}
	if !parsed.OK {
		return Charge{}, fmt.Errorf("cryptobot: createInvoice rejected: %s", snippet(respBody))
	}
	payURL := firstNonEmpty(parsed.Result.BotInvoiceURL, parsed.Result.MiniAppURL, parsed.Result.WebAppURL)
	if payURL == "" {
		return Charge{}, fmt.Errorf("cryptobot: no invoice url in response")
	}
	return Charge{
		ProviderPaymentID: parsed.Result.InvoiceID.String(),
		PayURL:            payURL,
		ExpiresAt:         int(parsed.Result.ExpirationDate),
	}, nil
}

func (c *CryptoBot) VerifyCallback(header http.Header, body []byte) (Callback, error) {
	signature := header.Get("Crypto-Pay-API-Signature")
	if signature == "" {
		return Callback{}, fmt.Errorf("cryptobot: missing signature")
	}
	if !c.verifySignature(signature, body) {
		return Callback{}, fmt.Errorf("cryptobot: invalid signature")
	}
	var payload struct {
		UpdateType string `json:"update_type"`
		Payload    struct {
			InvoiceID json.Number `json:"invoice_id"`
			Status    string      `json:"status"`
			PaidAt    int64       `json:"paid_at"`
			Amount    string      `json:"amount"`
		} `json:"payload"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return Callback{}, fmt.Errorf("cryptobot: decode callback: %w", err)
	}
	paid := payload.UpdateType == "invoice_paid"
	status := payload.Payload.Status
	if status == "" && paid {
		status = "paid"
	}
	return Callback{
		ProviderPaymentID: payload.Payload.InvoiceID.String(),
		Status:            status,
		Paid:              paid,
		PaidAt:            int(payload.Payload.PaidAt),
		Amount:            payload.Payload.Amount,
		Currency:          "USD",
	}, nil
}

func (c *CryptoBot) verifySignature(signature string, body []byte) bool {
	key := sha256.Sum256([]byte(c.token))
	mac := hmac.New(sha256.New, key[:])
	mac.Write(body)
	expected := hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(expected), []byte(signature))
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func snippet(b []byte) string {
	const max = 200
	if len(b) > max {
		b = b[:max]
	}
	return strconv.Quote(string(b))
}
