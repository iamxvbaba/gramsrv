package domain

// On-ramp (payments.getOnramp*/createOnrampSession): buying crypto into the
// user's wallet through an external fiat/crypto gateway. These are transport
// agnostic DTOs; the rpc layer maps them to the onramp* TL types.

// OnrampProvider is one configured gateway's public metadata.
type OnrampProvider struct {
	ID     string
	Name   string
	Crypto []string
	Base   []string
	// Capability flags mirror onrampProviderInfo's flags: the client only calls
	// the matching method when the flag is set.
	SupportsBaseCurrencies bool
	SupportsLimits         bool
	SupportsQuote          bool
}

// OnrampMethodAvailability is one payment method's availability.
type OnrampMethodAvailability struct {
	Available     bool
	PaymentMethod string
}

// OnrampAvailability is payments.getOnrampAvailability.
type OnrampAvailability struct {
	Allowed     bool
	BuyAllowed  bool
	CountryCode string
	State       string
	Methods     []OnrampMethodAvailability
}

// OnrampLimits is payments.getOnrampLimits.
type OnrampLimits struct {
	Provider        string
	BaseCurrency    string
	BaseMinAmount   string
	BaseMaxAmount   string
	CryptoCurrency  string
	CryptoMinAmount string
	CryptoMaxAmount string
	PaymentMethod   string
}

// OnrampQuoteRequest is payments.getOnrampQuote.
type OnrampQuoteRequest struct {
	Provider       string
	CryptoCurrency string
	BaseCurrency   string
	BaseAmount     string
	CryptoAmount   string
	PaymentMethod  string
}

// OnrampQuote is the priced conversion.
type OnrampQuote struct {
	Provider         string
	BaseCurrency     string
	BaseAmount       string
	CryptoCurrency   string
	CryptoAmount     string
	CryptoPrice      string
	FeeAmount        string
	ExtraFeeAmount   string
	NetworkFeeAmount string
	TotalAmount      string
	PaymentMethod    string
	ExpiresDate      int
}

// OnrampSessionRequest is payments.createOnrampSession.
type OnrampSessionRequest struct {
	UserID         int64
	Provider       string
	CryptoCurrency string
	Address        string
	PaymentMethod  string
	BaseCurrency   string
	BaseAmount     string
	CryptoAmount   string
	Memo           string
	Theme          string
	SuccessURL     string
	FailURL        string
}

// OnrampSession is the created checkout.
type OnrampSession struct {
	Provider    string
	SessionID   string
	URL         string
	ExpiresDate int
}
