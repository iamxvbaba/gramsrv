// Package paymentproviders fronts external payment gateways for Stars and
// Premium fiat purchases. A server-hosted checkout page drives a Provider
// invoice; the provider's signed callback is the source of truth for payment,
// and the MTProto RPC layer settles only after the intent is paid.
package paymentproviders

import (
	"context"
	"net/http"
)

// Kind classifies a provider's rail for display and selection.
type Kind string

const (
	KindCrypto Kind = "crypto"
	KindFiat   Kind = "fiat"
)

// Provider is one external payment gateway. Implementations translate the
// generic checkout request into the gateway's own API and verify its callbacks.
type Provider interface {
	// ID is the stable lowercase identifier used in config and webhook paths.
	ID() string
	// DisplayName is the operator-facing label.
	DisplayName() string
	// Kind is the rail classification.
	Kind() Kind
	// Currency is the ISO 4217 currency the gateway invoices in.
	Currency() string
	// Create opens an invoice and returns its provider id and pay URL.
	Create(ctx context.Context, req ChargeRequest) (Charge, error)
	// VerifyCallback authenticates a raw callback and normalizes its status.
	// It must return an error for any request whose signature does not verify.
	// A provider whose callback carries no signature implements StatusChecker
	// instead: its callback is only a trigger, and ConfirmWebhook re-reads the
	// paid state through Check before anything is marked paid.
	VerifyCallback(header http.Header, body []byte) (Callback, error)
}

// BatchCallbackProvider is implemented by providers whose webhook envelope can
// carry several signed notifications in one HTTP request (Adyen batches). The
// Service processes every verified callback in order; a provider without this
// interface continues through VerifyCallback.
type BatchCallbackProvider interface {
	VerifyCallbacks(header http.Header, body []byte) ([]Callback, error)
}

// CallbackAckProvider exposes the exact response body a gateway expects for an
// accepted webhook. Providers without it accept the default "ok" body.
type CallbackAckProvider interface {
	CallbackAckBody() string
}

// ChargeRequest is the provider-agnostic invoice request. Amount and Currency
// are already in the provider's own currency and decimal-string form.
type ChargeRequest struct {
	Token       string
	OrderID     string
	Amount      string
	Currency    string
	Description string
	ReturnURL   string
	CallbackURL string
	BuyerUserID int64
	BuyerEmail  string
}

// Charge is a created provider invoice. PayURL is a redirect target; QRPayload
// is a payment string the checkout page renders as a QR code when the gateway
// has no hosted page (WeChat Native, Alipay precreate). A charge carries one or
// both.
type Charge struct {
	ProviderPaymentID string
	PayURL            string
	QRPayload         string
	ExpiresAt         int
}

// Callback is a verified provider callback in normalized form. Amount and
// Currency are the settled amount as the gateway reports it, in the gateway's
// invoice currency. The service requires both to be present, comparable to the
// intent currency and covering the invoiced amount before marking it paid; a
// provider whose Check response omits them cannot settle an intent.
type Callback struct {
	ProviderPaymentID string
	Status            string
	Paid              bool
	PaidAt            int
	Amount            string
	Currency          string
}
