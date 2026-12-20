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
	"path"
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
	certCtx, cancelCert := context.WithTimeout(context.Background(), 5*time.Second)
	key, err := p.certPublicKey(certCtx, certURL)
	cancelCert()
	if err != nil {
		return Callback{}, err
	}
	if !rsaVerifySHA256(key, []byte(message), sig) {
		return Callback{}, fmt.Errorf("paypal: invalid signature")
	}
	// Cache the key only now that it proved to sign this message.
	p.storeCert(certURL, key)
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
	eventType := strings.ToUpper(strings.TrimSpace(event.EventType))
	// The intent is keyed by the order id we created: a capture event carries it
	// in related_ids, an order event in resource.id.
	providerID := event.Resource.SupplementaryData.RelatedIDs.OrderID
	if providerID == "" {
		providerID = event.Resource.ID
	}
	paid := eventType == "PAYMENT.CAPTURE.COMPLETED" &&
		strings.EqualFold(strings.TrimSpace(event.Resource.Status), "COMPLETED")
	// A buyer approval leaves the order APPROVED but does not move money:
	// something must capture it. Surface the approval as a trigger so the
	// service calls Check, which performs the capture and reads the settled
	// amount back from PayPal.
	trigger := eventType == "CHECKOUT.ORDER.APPROVED"
	return Callback{
		ProviderPaymentID: providerID,
		Status:            eventType,
		Paid:              paid || trigger,
		Amount:            event.Resource.Amount.Value,
		Currency:          strings.ToUpper(event.Resource.Amount.CurrencyCode),
	}, nil
}

// payPalOrder is the subset of an Orders v2 order the capture flow needs.
type payPalOrder struct {
	ID            string `json:"id"`
	Status        string `json:"status"`
	PurchaseUnits []struct {
		Amount struct {
			Value        string `json:"value"`
			CurrencyCode string `json:"currency_code"`
		} `json:"amount"`
		Payments struct {
			Captures []struct {
				ID     string `json:"id"`
				Status string `json:"status"`
				Amount struct {
					Value        string `json:"value"`
					CurrencyCode string `json:"currency_code"`
				} `json:"amount"`
			} `json:"captures"`
		} `json:"payments"`
	} `json:"purchase_units"`
}

// Check captures an approved order and reports the settled amount, so a PayPal
// checkout reaches "paid" even though PayPal never captures on its own.
func (p *PayPal) Check(ctx context.Context, providerPaymentID string) (Callback, error) {
	token, err := p.token(ctx)
	if err != nil {
		return Callback{}, err
	}
	order, err := p.getOrder(ctx, token, providerPaymentID)
	if err != nil {
		return Callback{}, err
	}
	if order.ID != "" && order.ID != providerPaymentID {
		return Callback{}, fmt.Errorf("paypal: order id mismatch: got %q want %q", order.ID, providerPaymentID)
	}
	if strings.EqualFold(strings.TrimSpace(order.Status), "APPROVED") {
		order, err = p.captureOrder(ctx, token, providerPaymentID)
		if err != nil {
			return Callback{}, err
		}
	}
	amount, currency, paid := paypalCaptureOutcome(order)
	return Callback{
		ProviderPaymentID: firstNonEmpty(order.ID, providerPaymentID),
		Status:            strings.ToUpper(strings.TrimSpace(order.Status)),
		Paid:              paid,
		Amount:            amount,
		Currency:          currency,
	}, nil
}

// getOrder reads an order's current state.
func (p *PayPal) getOrder(ctx context.Context, token, orderID string) (payPalOrder, error) {
	status, raw, err := doRequest(ctx, p.client, http.MethodGet, p.baseURL+"/v2/checkout/orders/"+url.PathEscape(orderID), headerBearer(token), nil)
	if err != nil {
		return payPalOrder{}, fmt.Errorf("paypal: get order: %w", err)
	}
	if status != http.StatusOK {
		return payPalOrder{}, fmt.Errorf("paypal: get order status %d: %s", status, snippet(raw))
	}
	var order payPalOrder
	if err := json.Unmarshal(raw, &order); err != nil {
		return payPalOrder{}, fmt.Errorf("paypal: decode order: %w", err)
	}
	return order, nil
}

// captureOrder captures an approved order's payment.
func (p *PayPal) captureOrder(ctx context.Context, token, orderID string) (payPalOrder, error) {
	header := headerBearer(token)
	header.Set("Prefer", "return=representation")
	header.Set("PayPal-Request-Id", orderID+"-capture")
	status, raw, err := doRequest(ctx, p.client, http.MethodPost, p.baseURL+"/v2/checkout/orders/"+url.PathEscape(orderID)+"/capture", header, []byte("{}"))
	if err != nil {
		return payPalOrder{}, fmt.Errorf("paypal: capture order: %w", err)
	}
	if status != http.StatusOK && status != http.StatusCreated {
		return payPalOrder{}, fmt.Errorf("paypal: capture status %d: %s", status, snippet(raw))
	}
	var order payPalOrder
	if err := json.Unmarshal(raw, &order); err != nil {
		return payPalOrder{}, fmt.Errorf("paypal: decode capture: %w", err)
	}
	return order, nil
}

// paypalCaptureOutcome reports the settled amount and whether the order paid.
func paypalCaptureOutcome(order payPalOrder) (string, string, bool) {
	for _, unit := range order.PurchaseUnits {
		for _, capture := range unit.Payments.Captures {
			if strings.EqualFold(strings.TrimSpace(capture.Status), "COMPLETED") {
				return capture.Amount.Value, strings.ToUpper(capture.Amount.CurrencyCode), true
			}
		}
	}
	// Fall back to the order status when the capture block is absent.
	if strings.EqualFold(strings.TrimSpace(order.Status), "COMPLETED") && len(order.PurchaseUnits) > 0 {
		amount := order.PurchaseUnits[0].Amount
		return amount.Value, strings.ToUpper(amount.CurrencyCode), true
	}
	return "", "", false
}

// paypalCertCacheMax bounds the webhook certificate cache so a stream of forged
// callbacks cannot grow it without limit.
const paypalCertCacheMax = 4

// certPublicKey returns the signing key for certURL, reading the bounded cache
// or downloading it. It does not populate the cache; the caller stores the key
// only after the signature verifies.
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
	return p.fetchCert(ctx, certURL)
}

// storeCert caches a verified signing key, resetting the cache once it is full.
func (p *PayPal) storeCert(certURL string, key *rsa.PublicKey) {
	p.certMu.Lock()
	defer p.certMu.Unlock()
	if len(p.certCache) >= paypalCertCacheMax {
		p.certCache = make(map[string]*rsa.PublicKey)
	}
	p.certCache[certURL] = key
}

// downloadCert fetches a PayPal webhook certificate and parses its RSA key. The
// URL is restricted to PayPal hosts so a forged header cannot turn the webhook
// endpoint into an SSRF probe.
func (p *PayPal) downloadCert(ctx context.Context, certURL string) (*rsa.PublicKey, error) {
	parsed, err := url.Parse(certURL)
	if err != nil || parsed.Scheme != "https" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, fmt.Errorf("paypal: invalid certificate url")
	}
	if port := parsed.Port(); port != "" && port != "443" {
		return nil, fmt.Errorf("paypal: unexpected certificate port %q", port)
	}
	host := strings.ToLower(parsed.Hostname())
	if host != "paypal.com" && !strings.HasSuffix(host, ".paypal.com") {
		return nil, fmt.Errorf("paypal: untrusted certificate host %q", host)
	}
	cleanPath := path.Clean(parsed.Path)
	if strings.Contains(parsed.Path, "..") || !strings.HasPrefix(cleanPath, "/v1/notifications/certs/") || cleanPath == "/v1/notifications/certs/" {
		return nil, fmt.Errorf("paypal: unexpected certificate path %q", parsed.Path)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, certURL, nil)
	if err != nil {
		return nil, err
	}
	client := *p.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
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
