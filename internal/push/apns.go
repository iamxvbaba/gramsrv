package push

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"telesrv/internal/domain"
)

const (
	defaultAPNsBaseURL        = "https://api.push.apple.com"
	defaultAPNsSandboxBaseURL = "https://api.sandbox.push.apple.com"
	defaultAPNsProviderTTL    = 50 * time.Minute
	defaultAPNsRequestTimeout = 10 * time.Second
	maxAPNsPayloadBytes       = 4096
)

// APNsSender delivers encrypted notifications through Apple's HTTP/2 provider
// API using token-based (.p8 ES256) authentication.
//
// The payload is a mutable-content notification carrying the same MTProto-v2
// encrypted `p` blob as FCM, so a notification service extension can decrypt
// it client-side. Apple credentials are operator-supplied and optional.
type APNsSender struct {
	key            *ecdsa.PrivateKey
	keyID          string
	teamID         string
	topic          string
	baseURL        string
	sandboxBaseURL string
	timeout        time.Duration
	client         *http.Client
	now            func() time.Time
	tokenMu        sync.Mutex
	jwt            string
	jwtExpiry      time.Time
}

// APNsClient is the narrow interface the push Service uses for APNs delivery.
type APNsClient interface {
	Send(ctx context.Context, token domain.PushToken, payload []byte) error
}

// NewAPNsSender builds an APNs sender from a PEM-encoded PKCS#8 P-256 key,
// key id, team id and app bundle id (apns-topic). baseURL defaults to the
// production Apple endpoint; tests/proxies may override it.
func NewAPNsSender(keyPEM []byte, keyID, teamID, topic, baseURL string, timeout time.Duration) (*APNsSender, error) {
	return NewAPNsSenderWithSandboxURL(keyPEM, keyID, teamID, topic, baseURL, "", timeout)
}

// NewAPNsSenderWithSandboxURL is NewAPNsSender with an explicit sandbox
// endpoint. Production callers leave sandboxBaseURL empty: when baseURL is
// also empty the sender uses Apple's production and sandbox hosts; when a
// baseURL override is supplied (tests/proxies) it is used for both
// environments unless sandboxBaseURL is explicitly set.
func NewAPNsSenderWithSandboxURL(keyPEM []byte, keyID, teamID, topic, baseURL, sandboxBaseURL string, timeout time.Duration) (*APNsSender, error) {
	keyID = strings.TrimSpace(keyID)
	teamID = strings.TrimSpace(teamID)
	topic = strings.TrimSpace(topic)
	if keyID == "" || teamID == "" || topic == "" {
		return nil, errors.New("apns: key id, team id and topic are required")
	}
	key, err := parseAPNsPrivateKey(keyPEM)
	if err != nil {
		return nil, err
	}
	customBase := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	baseURL = customBase
	if baseURL == "" {
		baseURL = defaultAPNsBaseURL
	}
	sandboxBaseURL = strings.TrimRight(strings.TrimSpace(sandboxBaseURL), "/")
	if sandboxBaseURL == "" {
		if customBase != "" {
			sandboxBaseURL = baseURL
		} else {
			sandboxBaseURL = defaultAPNsSandboxBaseURL
		}
	}
	if timeout <= 0 {
		timeout = defaultAPNsRequestTimeout
	}
	transport := &http.Transport{
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          16,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   timeout,
		ResponseHeaderTimeout: timeout,
	}
	return &APNsSender{
		key:            key,
		keyID:          keyID,
		teamID:         teamID,
		topic:          topic,
		baseURL:        baseURL,
		sandboxBaseURL: sandboxBaseURL,
		timeout:        timeout,
		client:         &http.Client{Timeout: timeout, Transport: transport, CheckRedirect: noRedirect},
		now:            time.Now,
	}, nil
}

func parseAPNsPrivateKey(raw []byte) (*ecdsa.PrivateKey, error) {
	block, _ := pem.Decode(bytes.TrimSpace(raw))
	if block == nil {
		return nil, errors.New("apns: private key is not PEM")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("apns: parse PKCS#8 private key: %w", err)
	}
	key, ok := parsed.(*ecdsa.PrivateKey)
	if !ok || key.Curve != elliptic.P256() {
		return nil, errors.New("apns: private key must be an ECDSA P-256 key")
	}
	return key, nil
}

func (s *APNsSender) providerToken() (string, error) {
	s.tokenMu.Lock()
	defer s.tokenMu.Unlock()
	now := time.Now()
	if s.now != nil {
		now = s.now()
	}
	if s.jwt != "" && now.Before(s.jwtExpiry) {
		return s.jwt, nil
	}
	header, _ := json.Marshal(map[string]any{"alg": "ES256", "kid": s.keyID})
	claims, _ := json.Marshal(map[string]any{"iss": s.teamID, "iat": now.Unix()})
	signingInput := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(claims)
	digest := sha256.Sum256([]byte(signingInput))
	r, sig, err := ecdsa.Sign(rand.Reader, s.key, digest[:])
	if err != nil {
		return "", fmt.Errorf("apns: sign provider token: %w", err)
	}
	raw := make([]byte, 64)
	r.FillBytes(raw[:32])
	sig.FillBytes(raw[32:])
	token := signingInput + "." + base64.RawURLEncoding.EncodeToString(raw)
	s.jwt = token
	s.jwtExpiry = now.Add(defaultAPNsProviderTTL)
	return token, nil
}

// Send posts one notification payload to Apple's device endpoint.
func (s *APNsSender) Send(ctx context.Context, token domain.PushToken, payload []byte) error {
	if s == nil {
		return errors.New("apns: sender not configured")
	}
	deviceToken := strings.TrimSpace(token.Token)
	if deviceToken == "" {
		return errors.New("apns: empty device token")
	}
	if !domain.ValidAPNsDeviceToken(deviceToken) {
		return errors.New("apns: invalid device token")
	}
	baseURL := s.baseURL
	if token.AppSandbox && s.sandboxBaseURL != "" {
		baseURL = s.sandboxBaseURL
	}
	endpoint := baseURL + "/3/device/" + url.PathEscape(deviceToken)
	for attempt := 0; ; attempt++ {
		providerToken, err := s.providerToken()
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
		if err != nil {
			return err
		}
		req.Header.Set("authorization", "bearer "+providerToken)
		req.Header.Set("apns-topic", s.topic)
		if apnsPayloadIsBackground(payload) {
			req.Header.Set("apns-push-type", "background")
			req.Header.Set("apns-priority", "5")
		} else {
			req.Header.Set("apns-push-type", "alert")
			req.Header.Set("apns-priority", "10")
		}
		req.Header.Set("content-type", "application/json")
		resp, err := s.client.Do(req)
		if err != nil {
			return err
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
		_ = resp.Body.Close()
		var parsed struct {
			Reason string `json:"reason"`
		}
		_ = json.Unmarshal(body, &parsed)
		if resp.StatusCode == http.StatusForbidden && isRejectedAPNsProviderReason(parsed.Reason) && attempt == 0 {
			s.invalidateProviderToken(providerToken)
			continue
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return nil
		}
		switch {
		case resp.StatusCode == http.StatusGone:
			return ErrTokenUnregistered
		case resp.StatusCode == http.StatusBadRequest && isUnregisteredAPNsReason(parsed.Reason):
			return ErrTokenUnregistered
		}
		reason := strings.TrimSpace(string(body))
		if parsed.Reason != "" {
			reason = parsed.Reason
		}
		return fmt.Errorf("apns send: status %d: %s", resp.StatusCode, reason)
	}
}

func (s *APNsSender) invalidateProviderToken(used string) {
	s.tokenMu.Lock()
	defer s.tokenMu.Unlock()
	if s.jwt == used {
		s.jwt = ""
		s.jwtExpiry = time.Time{}
	}
}

func apnsPayloadIsBackground(payload []byte) bool {
	var envelope struct {
		APS map[string]json.RawMessage `json:"aps"`
	}
	if err := json.Unmarshal(payload, &envelope); err != nil {
		return false
	}
	_, hasAlert := envelope.APS["alert"]
	return !hasAlert
}

func isUnregisteredAPNsReason(reason string) bool {
	switch strings.TrimSpace(reason) {
	case "BadDeviceToken", "Unregistered":
		return true
	default:
		return false
	}
}

func isRejectedAPNsProviderReason(reason string) bool {
	switch strings.TrimSpace(reason) {
	case "ExpiredProviderToken", "InvalidProviderToken":
		return true
	default:
		return false
	}
}

// APNsPayload builds the mutable-content APNs payload for one notification:
// the root `p` field is the same sealed MTProto-v2 blob FCM sends, and the
// unencrypted aps alert carries only the localization key (never message text,
// chat names, or loc-args) so a notification service extension can decrypt the
// sealed payload before display.
func APNsPayload(secret []byte, n Notification) ([]byte, error) {
	if len(secret) < 128 {
		return nil, errSecretTooShort
	}
	payload, err := buildAPNsPayload(secret, n)
	if err != nil || len(payload) <= maxAPNsPayloadBytes {
		return payload, err
	}
	// APNs rejects payloads over 4096 bytes. Keep the notification and IDs but
	// bound the human-readable body so a long message still delivers and the
	// full content remains available after the client syncs.
	compact := n
	compact.Title = truncatePushRunes(compact.Title, 128)
	compact.Description = truncatePushRunes(compact.Description, 128)
	if len(compact.LocArgs) > 0 {
		args := append([]string(nil), compact.LocArgs...)
		for i := range args {
			args[i] = truncatePushRunes(args[i], 128)
		}
		compact.LocArgs = args
	}
	payload, err = buildAPNsPayload(secret, compact)
	if err != nil || len(payload) <= maxAPNsPayloadBytes {
		return payload, err
	}
	compact.LocArgs = nil
	compact.Custom = nil
	compact.Title = truncatePushRunes(compact.Title, 64)
	compact.Description = ""
	payload, err = buildAPNsPayload(secret, compact)
	if err != nil {
		return nil, err
	}
	if len(payload) > maxAPNsPayloadBytes {
		return nil, fmt.Errorf("apns: payload exceeds %d bytes", maxAPNsPayloadBytes)
	}
	return payload, nil
}

func truncatePushRunes(value string, max int) string {
	if max <= 0 {
		return ""
	}
	runes := []rune(value)
	if len(runes) <= max {
		return value
	}
	return string(runes[:max])
}

func buildAPNsPayload(secret []byte, n Notification) ([]byte, error) {
	plaintext, err := n.plaintext()
	if err != nil {
		return nil, err
	}
	sealed, err := encryptPushPayload(secret, plaintext)
	if err != nil {
		return nil, err
	}
	aps := map[string]any{"mutable-content": 1}
	if n.Muted {
		aps["content-available"] = 1
	} else {
		locKey := strings.TrimSpace(n.LocKey)
		if locKey == "" {
			locKey = "MESSAGE_TEXT"
		}
		aps["alert"] = map[string]any{"loc-key": locKey}
		if n.Sound != "" {
			aps["sound"] = n.Sound
		} else {
			aps["sound"] = "default"
		}
	}
	return json.Marshal(map[string]any{"aps": aps, "p": sealed})
}
