package domain

import (
	"errors"
	"time"
)

// TON Connect server-side session model.
//
// telesrv acts as the wallet backend for the client's built-in TON Connect
// wallet: a dapp opens a session, the wallet client registers its key, signs a
// challenge, and then claims and answers the dapp's requests. These types are
// transport-agnostic; the RPC layer maps them to wallet.tonConnect* objects.

// TON Connect session / request errors. They map to tgerr codes in the RPC
// layer.
var (
	ErrTonConnectSessionNotFound  = errors.New("ton connect session not found")
	ErrTonConnectRequestNotFound  = errors.New("ton connect request not found")
	ErrTonConnectChallengeInvalid = errors.New("ton connect challenge invalid")
	ErrTonConnectManifestInvalid  = errors.New("ton connect manifest invalid")
	ErrTonConnectInputInvalid     = errors.New("ton connect input invalid")
	ErrTonConnectClosed           = errors.New("ton connect session closed")
	ErrTonConnectUnsupported      = errors.New("ton connect unsupported")
)

// TON Connect request lifecycle.
const (
	TonConnectRequestPending   = "pending"
	TonConnectRequestClaimed   = "claimed"
	TonConnectRequestResponded = "responded"
	TonConnectRequestDeclined  = "declined"
)

// TON Connect limits. A body is a serialized TON Connect message; they are
// small, and bounding them keeps a hostile dapp from exhausting memory.
const (
	MaxTonConnectBodyBytes     = 64 << 10
	MaxTonConnectManifestBytes = 64 << 10
	MaxTonConnectClientID      = 256
	MaxTonConnectManifestURL   = 2048
	MaxTonConnectSessions      = 32
	MaxTonConnectRequests      = 64
	TonConnectChallengeBytes   = 32
	TonConnectNonceBytes       = 32
	// TonConnectTokenBytes is the size of the unguessable bridge capability. The
	// session row id is sequential, so it must never be used as a capability.
	TonConnectTokenBytes = 32
)

// TonConnectSessionTTL bounds how long a dapp session may stay open for bridge
// traffic. After it, the token stops working and the row is prunable.
const TonConnectSessionTTL = 24 * time.Hour

// TonConnectManifest is the dapp metadata resolved from its manifest URL.
type TonConnectManifest struct {
	URL     string
	Name    string
	IconURL string
}

// TonConnectSession is one wallet<->dapp session.
type TonConnectSession struct {
	ID           int64
	UserID       int64
	DappClientID string
	// Token is the unguessable bridge capability a dapp presents (instead of the
	// sequential row id) to enqueue and poll requests.
	Token        string
	ClientID     string
	Nonce        []byte
	Manifest     TonConnectManifest
	// ManifestError is non-zero when the manifest could not be fetched or
	// validated; the session is still usable.
	ManifestError int
	Pending       bool
	Closing       bool
	Closed        bool
	Date          time.Time
	// EventID is the monotonic event counter the client polls.
	EventID int64
	// Challenge is the registration challenge the wallet client must sign.
	Challenge []byte
	// PublicKey and Address are filled once the connect result verifies.
	PublicKey []byte
	Address   string
}

// TonConnectRequest is one dapp request queued on a session.
type TonConnectRequest struct {
	SessionID    int64
	MsgID        int
	AppRequestID string
	Body         []byte
	Expires      time.Time
	Topic        string
	TraceID      string
	State        string
	// ChallengeAnswer is the wallet client's signature answering this request.
	ChallengeAnswer []byte
	// Response is the wallet client's serialized answer for the dapp.
	Response []byte
	Created  time.Time
}

// Pending reports whether the request still needs the wallet's attention.
func (r TonConnectRequest) Pending() bool {
	return r.State == TonConnectRequestPending || r.State == ""
}

// Expired reports whether the request's TTL has passed.
func (r TonConnectRequest) Expired(now time.Time) bool {
	return !r.Expires.IsZero() && !now.Before(r.Expires)
}

// ValidTonConnectClientID bounds a dapp client id.
func ValidTonConnectClientID(id string) bool {
	return id != "" && len(id) <= MaxTonConnectClientID
}
