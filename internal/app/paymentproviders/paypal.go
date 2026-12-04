package paymentproviders

import (
	"bytes"
	"context"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"hash/crc32"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// PayPal is a worldwide fiat acquirer using PayPal Orders v2. An order is
// created with an OAuth2 bearer token and the payer is redirected to the
// returned approval link; the callback is verified against the RSA public key
// PayPal publishes for the webhook certificate.
type PayPal struct {
	clientID  string
	secret    string
	webhookID string
	baseURL   string
	currency  string
	brandName string
	client    *http.Client

	mu          sync.Mutex
	accessToken string
	tokenExpiry time.Time

	certMu    sync.Mutex
	certCache map[string]*rsa.PublicKey

	// fetchCert downloads and parses the webhook signing certificate. It is a
	// field so tests can supply a key without reaching the network.
	fetchCert func(ctx context.Context, certURL string) (*rsa.PublicKey, error)
}

// PayPalConfig configures a PayPal provider.
type PayPalConfig struct {
	ClientID   string
	Secret     string
	WebhookID  string
	BaseURL    string
	Currency   string
	BrandName  string
	HTTPClient *http.Client
}

// NewPayPal builds a PayPal provider. A blank currency defaults to USD and a
// blank base URL to the production REST API.
func NewPayPal(cfg PayPalConfig) *PayPal {
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		base = "https://api-m.paypal.com"
	}
	currency := strings.ToUpper(strings.TrimSpace(cfg.Currency))
	if currency == "" {
		currency = "USD"
	}
	client := cfg.HTTPClient
	if client == nil {
		client = newHTTPClient()
	}
	p := &PayPal{
		clientID: cfg.ClientID, secret: cfg.Secret, webhookID: cfg.WebhookID,
		baseURL: base, currency: currency, brandName: strings.TrimSpace(cfg.BrandName),
		client: client, certCache: make(map[string]*rsa.PublicKey),
	}
	p.fetchCert = p.downloadCert
	return p
}

func (p *PayPal) ID() string          { return "paypal" }
func (p *PayPal) DisplayName() string { return "PayPal" }
func (p *PayPal) Kind() Kind          { return KindFiat }
func (p *PayPal) Currency() string    { return p.currency }

// token returns a cached OAuth2 client-credentials access token.
func (p *PayPal) token(ctx context.Context) (string, error) {
	p.mu.Lock()
	if p.accessToken != "" && time.Now().Before(p.tokenExpiry) {
		token := p.accessToken
		p.mu.Unlock()
		return token, nil
	}
	p.mu.Unlock()

	form := url.Values{"grant_type": {"client_credentials"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/v1/oauth2/token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.SetBasicAuth(p.clientID, p.secret)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := p.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("paypal: oauth: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", fmt.Errorf("paypal: oauth read: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("paypal: oauth status %d: %s", resp.StatusCode, snippet(body))
	}
	var parsed struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", fmt.Errorf("paypal: oauth decode: %w", err)
	}
	if parsed.AccessToken == "" {
		return "", fmt.Errorf("paypal: oauth rejected: %s", snippet(body))
	}
	ttl := time.Duration(parsed.ExpiresIn) * time.Second
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	p.mu.Lock()
	p.accessToken = parsed.AccessToken
	p.tokenExpiry = time.Now().Add(ttl - time.Minute)
	p.mu.Unlock()
	return parsed.AccessToken, nil
}

func (p *PayPal) Create(ctx context.Context, req ChargeRequest) (Charge, error) {
	token, err := p.token(ctx)
	if err != nil {
		return Charge{}, err
	}
	description := strings.TrimSpace(req.Description)
	if description == "" {
		description = "Purchase"
	}
	unit := map[string]any{
		"reference_id": req.Token,
		"custom_id":    req.Token,
		"description":  description,
		"amount":       map[string]any{"currency_code": p.currency, "value": req.Amount},
	}
	order := map[string]any{
		"intent":         "CAPTURE",
		"purchase_units": []any{unit},
	}
	if req.ReturnURL != "" {
		experience := map[string]any{
			"return_url":  req.ReturnURL,
			"cancel_url":  req.ReturnURL,
			"user_action": "PAY_NOW",
		}
		if p.brandName != "" {
			experience["brand_name"] = p.brandName
		}
		order["payment_source"] = map[string]any{"paypal": map[string]any{"experience_context": experience}}
	}
	serialized, err := marshalCompact(order)
	if err != nil {
		return Charge{}, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/v2/checkout/orders", bytes.NewReader([]byte(serialized)))
	if err != nil {
		return Charge{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+token)
	httpReq.Header.Set("Prefer", "return=representation")
	if req.Token != "" {
		httpReq.Header.Set("PayPal-Request-Id", req.Token)
	}
	resp, err := p.client.Do(httpReq)
	if err != nil {
		return Charge{}, fmt.Errorf("paypal: create order: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return Charge{}, fmt.Errorf("paypal: read response: %w", err)
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return Charge{}, fmt.Errorf("paypal: create status %d: %s", resp.StatusCode, snippet(body))
	}
	var parsed struct {
		ID    string `json:"id"`
		Links []struct {
			Href string `json:"href"`
			Rel  string `json:"rel"`
		} `json:"links"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return Charge{}, fmt.Errorf("paypal: decode response: %w", err)
	}
	if parsed.ID == "" {
		return Charge{}, fmt.Errorf("paypal: incomplete response: %s", snippet(body))
	}
	payURL := ""
	for _, link := range parsed.Links {
		if link.Rel == "payer-action" || link.Rel == "approve" {
			payURL = link.Href
			break
		}
	}
	if payURL == "" {
		return Charge{}, fmt.Errorf("paypal: no approval link: %s", snippet(body))
	}
	return Charge{ProviderPaymentID: parsed.ID, PayURL: payURL}, nil
}

func (p *PayPal) VerifyCallback(header http.Header, body []byte) (Callback, error) {
	if p.webhookID == "" {
		return Callback{}, fmt.Errorf("paypal: webhook id not configured")
	}
	transmissionID := header.Get("Paypal-Transmission-Id")
	transmissionTime := header.Get("Paypal-Transmission-Time")
	signature := header.Get("Paypal-Transmission-Sig")
	certURL := header.Get("Paypal-Cert-Url")
	if transmissionID == "" || transmissionTime == "" || signature == "" || certURL == "" {
		return Callback{}, fmt.Errorf("paypal: missing signature headers")
	}
	message := transmissionID + "|" + transmissionTime + "|" + p.webhookID + "|" +
		strconv.FormatUint(uint64(crc32.ChecksumIEEE(body)), 10)
	sig, err := base64.StdEncoding.DecodeString(signature)
	if err != nil {
		return Callback{}, fmt.Errorf("paypal: decode signature: %w", err)
	}
	key, err := p.certPublicKey(context.Background(), certURL)
	if err != nil {
		return Callback{}, err
	}
	if !rsaVerifySHA256(key, []byte(message), sig) {
		return Callback{}, fmt.Errorf("paypal: invalid signature")
	}
	var event struct {
		EventType string `json:"event_type"`
		Resource  struct {
			ID     string `json:"id"`
			Status string `json:"status"`
			Amount struct {
				Value        string `json:"value"`
				CurrencyCode string `json:"currency_code"`
			} `json:"amount"`
			SupplementaryData struct {
				RelatedIDs struct {
					OrderID string `json:"order_id"`
				} `json:"related_ids"`
			} `json:"supplementary_data"`
		} `json:"resource"`
	}
	if err := json.Unmarshal(body, &event); err != nil {
		return Callback{}, fmt.Errorf("paypal: decode callback: %w", err)
	}
	paid := event.EventType == "PAYMENT.CAPTURE.COMPLETED" &&
		strings.EqualFold(strings.TrimSpace(event.Resource.Status), "COMPLETED")
	// The intent is keyed by the order id we created, which the capture event
	// carries in related_ids; fall back to the capture id for other events.
	providerID := event.Resource.SupplementaryData.RelatedIDs.OrderID
	if providerID == "" {
		providerID = event.Resource.ID
	}
	return Callback{
		ProviderPaymentID: providerID,
		Status:            event.EventType,
		Paid:              paid,
		Amount:            event.Resource.Amount.Value,
		Currency:          strings.ToUpper(event.Resource.Amount.CurrencyCode),
	}, nil
}

// certPublicKey returns the cached signing key for certURL, downloading it once.
func (p *PayPal) certPublicKey(ctx context.Context, certURL string) (*rsa.PublicKey, error) {
	p.certMu.Lock()
	if key, ok := p.certCache[certURL]; ok {
		p.certMu.Unlock()
		return key, nil
	}
	p.certMu.Unlock()
	if p.fetchCert == nil {
		return nil, fmt.Errorf("paypal: certificate fetcher not configured")
	}
	key, err := p.fetchCert(ctx, certURL)
	if err != nil {
		return nil, err
	}
	p.certMu.Lock()
	p.certCache[certURL] = key
	p.certMu.Unlock()
	return key, nil
}

// downloadCert fetches a PayPal webhook certificate and parses its RSA key. The
// URL is restricted to PayPal hosts so a forged header cannot turn the webhook
// endpoint into an SSRF probe.
func (p *PayPal) downloadCert(ctx context.Context, certURL string) (*rsa.PublicKey, error) {
	parsed, err := url.Parse(certURL)
	if err != nil || parsed.Scheme != "https" {
		return nil, fmt.Errorf("paypal: invalid certificate url")
	}
	host := strings.ToLower(parsed.Hostname())
	if host != "paypal.com" && !strings.HasSuffix(host, ".paypal.com") {
		return nil, fmt.Errorf("paypal: untrusted certificate host %q", host)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, certURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("paypal: fetch certificate: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("paypal: read certificate: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("paypal: certificate status %d", resp.StatusCode)
	}
	block, _ := pem.Decode(body)
	if block == nil {
		return nil, fmt.Errorf("paypal: certificate is not PEM")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("paypal: parse certificate: %w", err)
	}
	key, ok := cert.PublicKey.(*rsa.PublicKey)
	if !ok {
		return nil, fmt.Errorf("paypal: certificate is not RSA")
	}
	return key, nil
}
