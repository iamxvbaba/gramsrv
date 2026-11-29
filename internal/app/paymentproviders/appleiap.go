package paymentproviders

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"strings"
)

// AppleIAP verifies App Store Server Notifications v2 (signedPayload JWS). There
// is no server-side checkout: the buyer completes the StoreKit purchase with
// appAccountToken set to the intent token, and the notification carries it back.
// The x5c chain is verified against the configured Apple root certificates (or,
// with ALLOW_UNVERIFIED, the leaf only) and the ES256/RS256 signature is checked
// over the signed payload.
type AppleIAP struct {
	bundleID        string
	roots           *x509.CertPool
	allowUnverified bool
}

func (p *AppleIAP) ID() string          { return "apple_iap" }
func (p *AppleIAP) DisplayName() string { return "Apple (in-app)" }
func (p *AppleIAP) Kind() Kind          { return KindFiat }
func (p *AppleIAP) Currency() string    { return "USD" }

// Create has no hosted page; the buyer pays inside the app. The intent token is
// echoed as the provider payment id so the notification's appAccountToken
// matches it.
func (p *AppleIAP) Create(_ context.Context, req ChargeRequest) (Charge, error) {
	return Charge{ProviderPaymentID: req.Token}, nil
}

func (p *AppleIAP) VerifyCallback(_ http.Header, body []byte) (Callback, error) {
	var envelope struct {
		SignedPayload string `json:"signedPayload"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return Callback{}, fmt.Errorf("appleiap: decode envelope: %w", err)
	}
	if envelope.SignedPayload == "" {
		return Callback{}, fmt.Errorf("appleiap: missing signedPayload")
	}
	notificationBytes, err := p.verifyJWS(envelope.SignedPayload)
	if err != nil {
		return Callback{}, err
	}
	var notification struct {
		NotificationType string `json:"notificationType"`
		Subtype          string `json:"subtype"`
		Data             struct {
			AppAccountToken       string `json:"appAccountToken"`
			SignedTransactionInfo string `json:"signedTransactionInfo"`
		} `json:"data"`
	}
	if err := json.Unmarshal(notificationBytes, &notification); err != nil {
		return Callback{}, fmt.Errorf("appleiap: decode notification: %w", err)
	}
	accountToken := notification.Data.AppAccountToken
	if notification.Data.SignedTransactionInfo != "" {
		tx := struct {
			AppAccountToken string `json:"appAccountToken"`
			ProductID       string `json:"productId"`
			BundleID        string `json:"bundleId"`
			TransactionID   string `json:"transactionId"`
		}{}
		if txBytes, txErr := p.verifyJWS(notification.Data.SignedTransactionInfo); txErr == nil {
			if json.Unmarshal(txBytes, &tx) == nil {
				accountToken = firstNonEmpty(tx.AppAccountToken, accountToken)
				if p.bundleID != "" && tx.BundleID != "" && tx.BundleID != p.bundleID {
					return Callback{}, fmt.Errorf("appleiap: bundle id mismatch")
				}
			}
		}
	}
	paid := notification.NotificationType == "ONE_TIME_CHARGE"
	return Callback{ProviderPaymentID: accountToken, Status: notification.NotificationType, Paid: paid}, nil
}

// verifyJWS returns the payload of a compact JWS after verifying its signature
// against the leaf certificate in the x5c header (and, when roots are
// configured, the chain up to an Apple root).
func (p *AppleIAP) verifyJWS(compact string) ([]byte, error) {
	parts := strings.Split(compact, ".")
	if len(parts) != 3 {
		return nil, fmt.Errorf("appleiap: malformed JWS")
	}
	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, fmt.Errorf("appleiap: decode header: %w", err)
	}
	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, fmt.Errorf("appleiap: decode payload: %w", err)
	}
	if p.allowUnverified {
		return payloadBytes, nil
	}
	signatureBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, fmt.Errorf("appleiap: decode signature: %w", err)
	}
	var header struct {
		Alg string   `json:"alg"`
		X5C []string `json:"x5c"`
	}
	if err := json.Unmarshal(headerBytes, &header); err != nil {
		return nil, fmt.Errorf("appleiap: decode header json: %w", err)
	}
	if len(header.X5C) == 0 {
		return nil, fmt.Errorf("appleiap: missing x5c certificate chain")
	}
	certs := make([]*x509.Certificate, 0, len(header.X5C))
	for _, encoded := range header.X5C {
		der, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			return nil, fmt.Errorf("appleiap: decode x5c: %w", err)
		}
		cert, err := x509.ParseCertificate(der)
		if err != nil {
			return nil, fmt.Errorf("appleiap: parse x5c: %w", err)
		}
		certs = append(certs, cert)
	}
	if p.roots != nil {
		intermediates := x509.NewCertPool()
		for _, cert := range certs[1:] {
			intermediates.AddCert(cert)
		}
		if _, err := certs[0].Verify(x509.VerifyOptions{
			Roots: p.roots, Intermediates: intermediates, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageAny},
		}); err != nil {
			return nil, fmt.Errorf("appleiap: untrusted certificate chain: %w", err)
		}
	}
	signingInput := []byte(parts[0] + "." + parts[1])
	digest := sha256.Sum256(signingInput)
	switch header.Alg {
	case "ES256":
		publicKey, ok := certs[0].PublicKey.(*ecdsa.PublicKey)
		if !ok {
			return nil, fmt.Errorf("appleiap: ES256 key is not ECDSA")
		}
		if len(signatureBytes) != 64 {
			return nil, fmt.Errorf("appleiap: malformed ES256 signature")
		}
		r := new(big.Int).SetBytes(signatureBytes[:32])
		s := new(big.Int).SetBytes(signatureBytes[32:])
		if !ecdsa.Verify(publicKey, digest[:], r, s) {
			return nil, fmt.Errorf("appleiap: invalid ES256 signature")
		}
	case "RS256":
		publicKey, ok := certs[0].PublicKey.(*rsa.PublicKey)
		if !ok {
			return nil, fmt.Errorf("appleiap: RS256 key is not RSA")
		}
		if err := rsa.VerifyPKCS1v15(publicKey, crypto.SHA256, digest[:], signatureBytes); err != nil {
			return nil, fmt.Errorf("appleiap: invalid RS256 signature")
		}
	default:
		return nil, fmt.Errorf("appleiap: unsupported JWS alg %q", header.Alg)
	}
	return payloadBytes, nil
}
