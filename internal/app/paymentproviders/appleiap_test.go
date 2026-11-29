package paymentproviders

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"testing"
	"time"
)

func TestAppleIAPVerifiesSignedNotification(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("keygen: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("cert: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse cert: %v", err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	x5c := base64.StdEncoding.EncodeToString(der)

	transaction := map[string]any{
		"bundleId":        "com.example.app",
		"productId":       "com.example.app.stars.1000",
		"transactionId":   "2000000000000001",
		"appAccountToken": "intent-token-abc",
	}
	transactionJWS := signAppleJWS(t, key, x5c, transaction)
	notification := map[string]any{
		"notificationType": "ONE_TIME_CHARGE",
		"data": map[string]any{
			"appAccountToken":       "",
			"signedTransactionInfo": transactionJWS,
		},
	}
	envelope := map[string]any{"signedPayload": signAppleJWS(t, key, x5c, notification)}
	body, _ := json.Marshal(envelope)

	provider := &AppleIAP{bundleID: "com.example.app", roots: roots}
	cb, err := provider.VerifyCallback(nil, body)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if !cb.Paid || cb.ProviderPaymentID != "intent-token-abc" {
		t.Fatalf("unexpected callback: %+v", cb)
	}

	// A different bundle id must be rejected.
	mismatched := &AppleIAP{bundleID: "com.other.app", roots: roots}
	if _, err := mismatched.VerifyCallback(nil, body); err == nil {
		t.Fatal("expected bundle mismatch")
	}

	// Tampering with the payload must fail signature verification.
	envelope["signedPayload"] = signAppleJWS(t, key, x5c, map[string]any{"notificationType": "REFUND"}) + "x"
	tampered, _ := json.Marshal(envelope)
	if _, err := provider.VerifyCallback(nil, tampered); err == nil {
		t.Fatal("expected signature failure")
	}
}

// signAppleJWS builds an ES256 compact JWS with an x5c header, the shape App
// Store Server Notifications use.
func signAppleJWS(t *testing.T, key *ecdsa.PrivateKey, x5c string, payload map[string]any) string {
	t.Helper()
	header, _ := json.Marshal(map[string]any{"alg": "ES256", "x5c": []string{x5c}})
	payloadBytes, _ := json.Marshal(payload)
	signingInput := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(payloadBytes)
	digest := sha256.Sum256([]byte(signingInput))
	r, s, err := ecdsa.Sign(rand.Reader, key, digest[:])
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	signature := make([]byte, 64)
	r.FillBytes(signature[:32])
	s.FillBytes(signature[32:])
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(signature)
}
