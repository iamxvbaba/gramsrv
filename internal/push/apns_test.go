package push

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap/zaptest"

	"telesrv/internal/domain"
)

func testAPNsKeyPEM(t *testing.T) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate P-256 key: %v", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("marshal PKCS#8: %v", err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
}

func TestAPNsSenderNilReceiverFailsClosed(t *testing.T) {
	var sender *APNsSender
	err := sender.Send(context.Background(), domain.PushToken{TokenType: domain.PushTokenTypeAPNs, Token: "abcdef0123456789"}, []byte(`{}`))
	if err == nil || !strings.Contains(err.Error(), "not configured") {
		t.Fatalf("nil APNs sender err = %v, want not configured", err)
	}
}

func TestAPNsPayloadStaysWithinProviderLimitForLongMessage(t *testing.T) {
	secret := make([]byte, 256)
	for i := range secret {
		secret[i] = byte(i)
	}
	long := strings.Repeat("x", 12000)
	n := Notification{
		LocKey: "MESSAGE_TEXT", LocArgs: []string{"Alice", long}, Title: long, Description: long,
		Custom: map[string]any{"msg_id": 1, "from_id": 2}, UserID: 7,
	}
	payload, err := APNsPayload(secret, n)
	if err != nil {
		t.Fatalf("APNsPayload: %v", err)
	}
	if len(payload) > maxAPNsPayloadBytes {
		t.Fatalf("payload len = %d, want <= %d", len(payload), maxAPNsPayloadBytes)
	}
}

func TestAPNsSenderRequestShapeAndTokenAuth(t *testing.T) {
	var gotPath, gotAuth, gotTopic, gotPushType, gotPriority string
	var gotBody map[string]any
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("authorization")
		gotTopic = r.Header.Get("apns-topic")
		gotPushType = r.Header.Get("apns-push-type")
		gotPriority = r.Header.Get("apns-priority")
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.WriteHeader(http.StatusOK)
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()

	sender, err := NewAPNsSender(testAPNsKeyPEM(t), "KEYID123", "TEAM456", "net.telesrv.app", srv.URL, time.Second)
	if err != nil {
		t.Fatalf("NewAPNsSender: %v", err)
	}
	sender.client = srv.Client()
	secret := make([]byte, 256)
	for i := range secret {
		secret[i] = byte(i)
	}
	notification := Notification{LocKey: "MESSAGE_TEXT", LocArgs: []string{"Alice", "hi"}, UserID: 7}
	payload, err := APNsPayload(secret, notification)
	if err != nil {
		t.Fatalf("APNsPayload: %v", err)
	}
	token := domain.PushToken{UserID: 7, TokenType: domain.PushTokenTypeAPNs, Token: "device-token-123", Secret: secret}
	if err := sender.Send(context.Background(), token, payload); err != nil {
		t.Fatalf("APNs send: %v", err)
	}
	if gotPath != "/3/device/device-token-123" {
		t.Fatalf("path = %q", gotPath)
	}
	if gotTopic != "net.telesrv.app" || gotPushType != "alert" || gotPriority != "10" {
		t.Fatalf("headers topic=%q pushType=%q priority=%q", gotTopic, gotPushType, gotPriority)
	}
	if !strings.HasPrefix(gotAuth, "bearer ") {
		t.Fatalf("authorization = %q", gotAuth)
	}
	parts := strings.Split(strings.TrimPrefix(gotAuth, "bearer "), ".")
	if len(parts) != 3 {
		t.Fatalf("provider token parts = %d, want 3", len(parts))
	}
	headerJSON, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		t.Fatalf("decode header: %v", err)
	}
	var header map[string]any
	_ = json.Unmarshal(headerJSON, &header)
	if header["alg"] != "ES256" || header["kid"] != "KEYID123" {
		t.Fatalf("JWT header = %v", header)
	}
	claimsJSON, _ := base64.RawURLEncoding.DecodeString(parts[1])
	var claims map[string]any
	_ = json.Unmarshal(claimsJSON, &claims)
	if claims["iss"] != "TEAM456" || claims["iat"] == nil {
		t.Fatalf("JWT claims = %v", claims)
	}
	aps, _ := gotBody["aps"].(map[string]any)
	if aps["mutable-content"] != float64(1) || aps["sound"] != "default" {
		t.Fatalf("aps = %#v", aps)
	}
	alert, _ := aps["alert"].(map[string]any)
	if alert["loc-key"] != "MESSAGE_TEXT" {
		t.Fatalf("alert = %#v", alert)
	}
	sealed, _ := gotBody["p"].(string)
	if sealed == "" {
		t.Fatal("APNs payload missing encrypted p")
	}
	decoded := decryptPushPayload(t, secret, sealed)
	var decrypted Notification
	if err := json.Unmarshal(decoded, &decrypted); err != nil {
		t.Fatalf("decode sealed notification: %v", err)
	}
	if decrypted.LocKey != "MESSAGE_TEXT" || decrypted.UserID != 7 {
		t.Fatalf("decrypted notification = %+v", decrypted)
	}
}

func TestAPNsSenderMutedUsesBackgroundHeaders(t *testing.T) {
	var gotPushType, gotPriority string
	var gotBody map[string]any
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPushType = r.Header.Get("apns-push-type")
		gotPriority = r.Header.Get("apns-priority")
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.WriteHeader(http.StatusOK)
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()

	sender, err := NewAPNsSender(testAPNsKeyPEM(t), "KEYID123", "TEAM456", "net.telesrv.app", srv.URL, time.Second)
	if err != nil {
		t.Fatalf("NewAPNsSender: %v", err)
	}
	sender.client = srv.Client()
	secret := make([]byte, 256)
	for i := range secret {
		secret[i] = byte(i)
	}
	payload, err := APNsPayload(secret, Notification{LocKey: "MESSAGE_TEXT", LocArgs: []string{"Alice", "secret"}, Muted: true})
	if err != nil {
		t.Fatalf("APNsPayload: %v", err)
	}
	token := domain.PushToken{UserID: 7, TokenType: domain.PushTokenTypeAPNs, Token: "device-token-muted", Secret: secret}
	if err := sender.Send(context.Background(), token, payload); err != nil {
		t.Fatalf("APNs send: %v", err)
	}
	if gotPushType != "background" || gotPriority != "5" {
		t.Fatalf("headers pushType=%q priority=%q, want background/5", gotPushType, gotPriority)
	}
	aps, _ := gotBody["aps"].(map[string]any)
	if aps["content-available"] != float64(1) {
		t.Fatalf("aps = %#v, want content-available", aps)
	}
	if _, ok := aps["alert"]; ok {
		t.Fatalf("muted aps contained alert: %#v", aps)
	}
}

func TestAPNsSenderTokenInvalidation(t *testing.T) {
	cases := []struct {
		status int
		body   string
		want   error
	}{
		{http.StatusGone, `{}`, ErrTokenUnregistered},
		{http.StatusBadRequest, `{"reason":"BadDeviceToken"}`, ErrTokenUnregistered},
		{http.StatusBadRequest, `{"reason":"Unregistered"}`, ErrTokenUnregistered},
		{http.StatusBadRequest, `{"reason":"DeviceTokenNotForTopic"}`, nil},
		{http.StatusBadRequest, `{"reason":"BadTopic"}`, nil},
		{http.StatusTooManyRequests, `{"reason":"TooManyRequests"}`, nil},
	}
	for _, tc := range cases {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			_, _ = w.Write([]byte(tc.body))
		}))
		sender, err := NewAPNsSender(testAPNsKeyPEM(t), "kid", "team", "topic", srv.URL, time.Second)
		if err != nil {
			srv.Close()
			t.Fatalf("NewAPNsSender: %v", err)
		}
		err = sender.Send(context.Background(), domain.PushToken{Token: "dev"}, []byte(`{}`))
		srv.Close()
		if tc.want != nil {
			if err != tc.want {
				t.Fatalf("status %d body %s err = %v, want %v", tc.status, tc.body, err, tc.want)
			}
		} else if err == nil || err == ErrTokenUnregistered {
			t.Fatalf("status %d body %s err = %v, want ordinary error", tc.status, tc.body, err)
		}
	}
}

func TestAPNsSenderUsesSandboxEndpointForSandboxTokens(t *testing.T) {
	var productionHits, sandboxHits int
	prod := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		productionHits++
		w.WriteHeader(http.StatusOK)
	}))
	defer prod.Close()
	sandbox := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sandboxHits++
		w.WriteHeader(http.StatusOK)
	}))
	defer sandbox.Close()
	sender, err := NewAPNsSenderWithSandboxURL(testAPNsKeyPEM(t), "kid", "team", "topic", prod.URL, sandbox.URL, time.Second)
	if err != nil {
		t.Fatalf("NewAPNsSenderWithSandboxURL: %v", err)
	}
	payload := []byte(`{"aps":{"alert":{"loc-key":"MESSAGE_TEXT"}}}`)
	if err := sender.Send(context.Background(), domain.PushToken{Token: "prod-token", AppSandbox: false}, payload); err != nil {
		t.Fatalf("production send: %v", err)
	}
	if err := sender.Send(context.Background(), domain.PushToken{Token: "sandbox-token", AppSandbox: true}, payload); err != nil {
		t.Fatalf("sandbox send: %v", err)
	}
	if productionHits != 1 || sandboxHits != 1 {
		t.Fatalf("hits production=%d sandbox=%d, want 1/1", productionHits, sandboxHits)
	}
	if sender.baseURL != prod.URL || sender.sandboxBaseURL != sandbox.URL {
		t.Fatalf("base URLs = %q/%q, want %q/%q", sender.baseURL, sender.sandboxBaseURL, prod.URL, sandbox.URL)
	}
}

func TestAPNsSenderRejectsUnsafeDeviceTokens(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	sender, err := NewAPNsSender(testAPNsKeyPEM(t), "kid", "team", "topic", srv.URL, time.Second)
	if err != nil {
		t.Fatalf("NewAPNsSender: %v", err)
	}
	for _, token := range []string{"bad/token", "bad?token", "bad#token", "bad token", "bad%2f", strings.Repeat("a", domain.MaxAPNsDeviceTokenLength+1)} {
		if err := sender.Send(context.Background(), domain.PushToken{Token: token}, []byte(`{}`)); err == nil {
			t.Fatalf("token %q: expected rejection", token)
		}
	}
	if hits != 0 {
		t.Fatalf("unsafe tokens reached server %d times", hits)
	}
}

func TestAPNsSenderRetriesOnceWithFreshProviderToken(t *testing.T) {
	var calls int
	var auths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		auths = append(auths, r.Header.Get("authorization"))
		if calls == 1 {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"reason":"ExpiredProviderToken"}`))
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	sender, err := NewAPNsSender(testAPNsKeyPEM(t), "kid", "team", "topic", srv.URL, time.Second)
	if err != nil {
		t.Fatalf("NewAPNsSender: %v", err)
	}
	if err := sender.Send(context.Background(), domain.PushToken{Token: "device-token"}, []byte(`{}`)); err != nil {
		t.Fatalf("send after provider-token rejection: %v", err)
	}
	if calls != 2 || len(auths) != 2 || auths[0] == auths[1] {
		t.Fatalf("calls=%d auths=%v, want retry with a fresh provider token", calls, auths)
	}
}

type captureAPNsClient struct {
	payload []byte
	token   domain.PushToken
	calls   int
}

func (c *captureAPNsClient) Send(_ context.Context, token domain.PushToken, payload []byte) error {
	c.calls++
	c.token = token
	c.payload = append([]byte(nil), payload...)
	return nil
}

func TestServiceSendAPNSUsesEncryptedPayload(t *testing.T) {
	client := &captureAPNsClient{}
	service := NewService(nil, nil, zaptest.NewLogger(t)).WithAPNs(client)
	secret := make([]byte, 256)
	for i := range secret {
		secret[i] = byte(255 - i)
	}
	err := service.Send(context.Background(), domain.PushToken{
		UserID: 9, TokenType: domain.PushTokenTypeAPNs, Token: "apns-token", Secret: secret,
	}, Notification{LocKey: "MESSAGE_TEXT", LocArgs: []string{"Bob", "hello"}, UserID: 9})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if client.calls != 1 || client.token.Token != "apns-token" {
		t.Fatalf("capture = %+v", client)
	}
	var payload map[string]any
	if err := json.Unmarshal(client.payload, &payload); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	aps, _ := payload["aps"].(map[string]any)
	alert, _ := aps["alert"].(map[string]any)
	if _, ok := alert["loc-key"]; !ok {
		t.Fatalf("alert missing loc-key: %#v", alert)
	}
	if _, ok := alert["loc-args"]; ok {
		t.Fatalf("alert leaked loc-args: %#v", alert)
	}
	if _, ok := alert["title"]; ok {
		t.Fatalf("alert leaked title: %#v", alert)
	}
	if _, ok := alert["body"]; ok {
		t.Fatalf("alert leaked body: %#v", alert)
	}
	sealed, _ := payload["p"].(string)
	if sealed == "" {
		t.Fatalf("payload missing p: %s", client.payload)
	}
	decoded := decryptPushPayload(t, secret, sealed)
	var notification Notification
	_ = json.Unmarshal(decoded, &notification)
	if notification.LocKey != "MESSAGE_TEXT" || notification.UserID != 9 {
		t.Fatalf("decrypted = %+v", notification)
	}
}
