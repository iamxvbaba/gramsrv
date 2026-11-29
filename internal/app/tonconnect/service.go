// Package tonconnect is telesrv's TON Connect wallet backend.
//
// It holds the sessions a dapp opens with a user's built-in wallet, the
// registration challenge the wallet client signs, and the queue of dapp
// requests the client claims and answers. It is transport-agnostic: the RPC
// layer drives it through wallet.tonConnect*, and the HTTP bridge lets a dapp
// open a session and enqueue requests.
package tonconnect

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"go.uber.org/zap"

	"telesrv/internal/domain"
	"telesrv/internal/store"
)

// ManifestFetcher resolves a dapp manifest URL. A nil fetcher means manifests
// are simply not resolved; sessions still work.
type ManifestFetcher interface {
	FetchManifest(ctx context.Context, manifestURL string) (domain.TonConnectManifest, error)
}

// Service is the TON Connect use-case layer.
type Service struct {
	store    store.TonConnectStore
	manifest ManifestFetcher
	now      func() time.Time
	log      *zap.Logger
}

// Option configures the service.
type Option func(*Service)

// WithStore injects the session store. It is required.
func WithStore(s store.TonConnectStore) Option { return func(svc *Service) { svc.store = s } }

// WithManifestFetcher injects the dapp manifest resolver.
func WithManifestFetcher(f ManifestFetcher) Option { return func(svc *Service) { svc.manifest = f } }

// WithClock overrides the clock (tests).
func WithClock(now func() time.Time) Option { return func(svc *Service) { svc.now = now } }

// WithLogger attaches a logger.
func WithLogger(log *zap.Logger) Option { return func(svc *Service) { svc.log = log } }

// NewService builds the service. A nil store panics: an unconfigured TON
// Connect must be absent from the dependency set, not silently broken.
func NewService(opts ...Option) *Service {
	svc := &Service{now: time.Now, log: zap.NewNop()}
	for _, opt := range opts {
		if opt != nil {
			opt(svc)
		}
	}
	if svc.store == nil {
		panic("tonconnect: missing store")
	}
	return svc
}

// CreateSession opens a new session from a dapp's client id and manifest URL.
func (s *Service) CreateSession(ctx context.Context, userID int64, dappClientID, manifestURL string) (domain.TonConnectSession, error) {
	if userID <= 0 || !domain.ValidTonConnectClientID(dappClientID) {
		return domain.TonConnectSession{}, domain.ErrTonConnectInputInvalid
	}
	manifestURL = strings.TrimSpace(manifestURL)
	if !validManifestURL(manifestURL) {
		return domain.TonConnectSession{}, domain.ErrTonConnectManifestInvalid
	}
	nonce := make([]byte, domain.TonConnectNonceBytes)
	if _, err := rand.Read(nonce); err != nil {
		return domain.TonConnectSession{}, err
	}
	session := domain.TonConnectSession{
		UserID:       userID,
		DappClientID: dappClientID,
		Nonce:        nonce,
		Pending:      true,
		Date:         s.now().UTC(),
	}
	if s.manifest != nil {
		manifest, err := s.manifest.FetchManifest(ctx, manifestURL)
		if err != nil {
			session.ManifestError = 1
			s.log.Warn("ton connect manifest fetch failed", zap.Error(err))
		} else {
			session.Manifest = manifest
		}
	} else {
		session.Manifest = domain.TonConnectManifest{URL: manifestURL}
	}
	return s.store.CreateSession(ctx, session)
}

// Sessions lists a user's sessions.
func (s *Service) Sessions(ctx context.Context, userID int64) ([]domain.TonConnectSession, error) {
	if userID <= 0 {
		return nil, domain.ErrTonConnectInputInvalid
	}
	return s.store.Sessions(ctx, userID)
}

// NextEventID returns the session's next monotonic event id.
func (s *Service) NextEventID(ctx context.Context, userID, sessionID int64) (int64, error) {
	return s.store.NextEventID(ctx, userID, sessionID)
}

// VerifyOAuth authenticates a TON Connect login ("wallet OAuth"). It requires a
// session owned by the user that has already completed the connect handshake,
// then re-verifies the wallet's signature over the session challenge. Returning
// the session lets the caller bind the login request to the dapp the session was
// opened for (its manifest host). It never accepts an unconnected or closed
// session, so a wallet session cannot be silently treated as a plain login.
func (s *Service) VerifyOAuth(ctx context.Context, userID, sessionID int64, proofTimestamp int, proofSignature []byte) (domain.TonConnectSession, error) {
	if userID <= 0 || sessionID <= 0 || proofTimestamp <= 0 || len(proofSignature) != ed25519.SignatureSize {
		return domain.TonConnectSession{}, domain.ErrTonConnectChallengeInvalid
	}
	session, found, err := s.store.Session(ctx, userID, sessionID)
	if err != nil {
		return domain.TonConnectSession{}, err
	}
	if !found || session.Closed {
		return domain.TonConnectSession{}, domain.ErrTonConnectSessionNotFound
	}
	if session.Pending || len(session.PublicKey) != ed25519.PublicKeySize || session.Address == "" || len(session.Challenge) == 0 {
		return domain.TonConnectSession{}, domain.ErrTonConnectChallengeInvalid
	}
	// Bound the proof freshness so a captured signature cannot be replayed later.
	if delta := s.now().Unix() - int64(proofTimestamp); delta > oauthProofTTL || delta < -oauthProofTTL {
		return domain.TonConnectSession{}, domain.ErrTonConnectChallengeInvalid
	}
	if !ed25519.Verify(ed25519.PublicKey(session.PublicKey), session.Challenge, proofSignature) {
		return domain.TonConnectSession{}, domain.ErrTonConnectChallengeInvalid
	}
	return session, nil
}

// oauthProofTTL bounds how far a wallet-OAuth proof timestamp may drift.
const oauthProofTTL = int64(5 * 60)

// Pending returns a session and its requests. sessionID takes precedence; when
// it is zero, dappClientID selects the newest matching session.
func (s *Service) Pending(ctx context.Context, userID, sessionID int64, dappClientID string) (domain.TonConnectSession, []domain.TonConnectRequest, error) {
	session, found, err := s.resolveSession(ctx, userID, sessionID, dappClientID)
	if err != nil {
		return domain.TonConnectSession{}, nil, err
	}
	if !found {
		return domain.TonConnectSession{}, nil, domain.ErrTonConnectSessionNotFound
	}
	requests, err := s.store.Requests(ctx, userID, session.ID)
	if err != nil {
		return domain.TonConnectSession{}, nil, err
	}
	pending := make([]domain.TonConnectRequest, 0, len(requests))
	for _, request := range requests {
		if request.Pending() {
			pending = append(pending, request)
		}
	}
	return session, pending, nil
}

// RegisterKey binds the wallet client's id and returns a fresh challenge.
func (s *Service) RegisterKey(ctx context.Context, userID, sessionID int64, clientID string) (domain.TonConnectSession, error) {
	if !domain.ValidTonConnectClientID(clientID) {
		return domain.TonConnectSession{}, domain.ErrTonConnectInputInvalid
	}
	session, found, err := s.store.Session(ctx, userID, sessionID)
	if err != nil {
		return domain.TonConnectSession{}, err
	}
	if !found {
		return domain.TonConnectSession{}, domain.ErrTonConnectSessionNotFound
	}
	if session.Closed {
		return domain.TonConnectSession{}, domain.ErrTonConnectClosed
	}
	challenge := make([]byte, domain.TonConnectChallengeBytes)
	if _, err := rand.Read(challenge); err != nil {
		return domain.TonConnectSession{}, err
	}
	session.ClientID = clientID
	session.Challenge = challenge
	if err := s.store.UpdateSession(ctx, session); err != nil {
		return domain.TonConnectSession{}, err
	}
	return session, nil
}

// SubmitConnectResult verifies the wallet's answer to the registration
// challenge and records the wallet's public key and address.
func (s *Service) SubmitConnectResult(ctx context.Context, userID, sessionID int64, challengeAnswer, body []byte, traceID string, failed bool) (domain.TonConnectSession, error) {
	session, found, err := s.store.Session(ctx, userID, sessionID)
	if err != nil {
		return domain.TonConnectSession{}, err
	}
	if !found {
		return domain.TonConnectSession{}, domain.ErrTonConnectSessionNotFound
	}
	if session.Closed {
		return domain.TonConnectSession{}, domain.ErrTonConnectClosed
	}
	if failed {
		session.Pending = false
		session.Closing = true
		if err := s.store.UpdateSession(ctx, session); err != nil {
			return domain.TonConnectSession{}, err
		}
		return session, nil
	}
	if len(session.Challenge) == 0 {
		return domain.TonConnectSession{}, domain.ErrTonConnectChallengeInvalid
	}
	item, err := parseConnectItem(body)
	if err != nil {
		return domain.TonConnectSession{}, err
	}
	if len(challengeAnswer) != ed25519.SignatureSize || !ed25519.Verify(item.PublicKey, session.Challenge, challengeAnswer) {
		return domain.TonConnectSession{}, domain.ErrTonConnectChallengeInvalid
	}
	session.PublicKey = item.PublicKey
	session.Address = item.Address
	session.Pending = false
	if err := s.store.UpdateSession(ctx, session); err != nil {
		return domain.TonConnectSession{}, err
	}
	return session, nil
}

// ClaimRequest marks one dapp request claimed by the wallet (or declined).
func (s *Service) ClaimRequest(ctx context.Context, userID, sessionID int64, msgID int, appRequestID string, answer []byte, declined bool) (domain.TonConnectRequest, error) {
	if msgID <= 0 {
		return domain.TonConnectRequest{}, domain.ErrTonConnectInputInvalid
	}
	session, found, err := s.store.Session(ctx, userID, sessionID)
	if err != nil {
		return domain.TonConnectRequest{}, err
	}
	if !found {
		return domain.TonConnectRequest{}, domain.ErrTonConnectSessionNotFound
	}
	if session.Closed {
		return domain.TonConnectRequest{}, domain.ErrTonConnectClosed
	}
	return s.store.ClaimRequest(ctx, userID, sessionID, msgID, answer, declined)
}

// SubmitResponse stores the wallet's serialized answer for a dapp request.
func (s *Service) SubmitResponse(ctx context.Context, userID, sessionID int64, msgID int, body []byte, traceID string) (domain.TonConnectRequest, error) {
	if msgID <= 0 || len(body) == 0 || len(body) > domain.MaxTonConnectBodyBytes {
		return domain.TonConnectRequest{}, domain.ErrTonConnectInputInvalid
	}
	session, found, err := s.store.Session(ctx, userID, sessionID)
	if err != nil {
		return domain.TonConnectRequest{}, err
	}
	if !found {
		return domain.TonConnectRequest{}, domain.ErrTonConnectSessionNotFound
	}
	if session.Closed {
		return domain.TonConnectRequest{}, domain.ErrTonConnectClosed
	}
	return s.store.SubmitResponse(ctx, userID, sessionID, msgID, body)
}

// CloseSession closes a session.
func (s *Service) CloseSession(ctx context.Context, userID, sessionID int64, body []byte) (domain.TonConnectSession, error) {
	session, found, err := s.store.Session(ctx, userID, sessionID)
	if err != nil {
		return domain.TonConnectSession{}, err
	}
	if !found {
		return domain.TonConnectSession{}, domain.ErrTonConnectSessionNotFound
	}
	session.Closed = true
	session.Closing = false
	session.Pending = false
	if err := s.store.UpdateSession(ctx, session); err != nil {
		return domain.TonConnectSession{}, err
	}
	return session, nil
}

// EnqueueRequest is the dapp-facing entry point: it appends a request to a
// session. It is not user-authenticated because the dapp, not the user, calls
// it; the session id is the capability.
func (s *Service) EnqueueRequest(ctx context.Context, sessionID int64, appRequestID string, body []byte, expires time.Time, topic string) (domain.TonConnectRequest, error) {
	if sessionID <= 0 || len(body) == 0 || len(body) > domain.MaxTonConnectBodyBytes {
		return domain.TonConnectRequest{}, domain.ErrTonConnectInputInvalid
	}
	return s.store.EnqueueRequest(ctx, domain.TonConnectRequest{
		SessionID:    sessionID,
		AppRequestID: appRequestID,
		Body:         body,
		Expires:      expires,
		Topic:        topic,
		Created:      s.now().UTC(),
	})
}

// Requests returns a session's requests (used by the bridge to poll answers).
func (s *Service) Requests(ctx context.Context, sessionID int64) ([]domain.TonConnectRequest, error) {
	return s.store.RequestsBySession(ctx, sessionID)
}

func (s *Service) resolveSession(ctx context.Context, userID, sessionID int64, dappClientID string) (domain.TonConnectSession, bool, error) {
	if sessionID > 0 {
		return s.store.Session(ctx, userID, sessionID)
	}
	if dappClientID == "" {
		return domain.TonConnectSession{}, false, nil
	}
	sessions, err := s.store.Sessions(ctx, userID)
	if err != nil {
		return domain.TonConnectSession{}, false, err
	}
	for _, session := range sessions {
		if session.DappClientID == dappClientID {
			return session, true, nil
		}
	}
	return domain.TonConnectSession{}, false, nil
}

func validManifestURL(raw string) bool {
	if raw == "" || len(raw) > domain.MaxTonConnectManifestURL {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return (u.Scheme == "https" || u.Scheme == "http") && u.Host != ""
}

// connectItem is the ton_addr entry of a TON Connect connect event.
type connectItem struct {
	Address   string
	PublicKey ed25519.PublicKey
}

func parseConnectItem(body []byte) (connectItem, error) {
	if len(body) == 0 || len(body) > domain.MaxTonConnectBodyBytes {
		return connectItem{}, domain.ErrTonConnectChallengeInvalid
	}
	var event struct {
		Event   string `json:"event"`
		Payload struct {
			Items []struct {
				Name      string `json:"name"`
				Address   string `json:"address"`
				Network   string `json:"network"`
				PublicKey string `json:"publicKey"`
			} `json:"items"`
		} `json:"payload"`
	}
	if err := json.Unmarshal(body, &event); err != nil {
		return connectItem{}, domain.ErrTonConnectChallengeInvalid
	}
	for _, item := range event.Payload.Items {
		if item.Name != "ton_addr" {
			continue
		}
		pub, err := hex.DecodeString(item.PublicKey)
		if err != nil || len(pub) != ed25519.PublicKeySize {
			return connectItem{}, domain.ErrTonConnectChallengeInvalid
		}
		address, err := domain.CanonicalTONAddress(item.Address)
		if err != nil {
			return connectItem{}, domain.ErrTonConnectChallengeInvalid
		}
		return connectItem{Address: address, PublicKey: ed25519.PublicKey(pub)}, nil
	}
	return connectItem{}, domain.ErrTonConnectChallengeInvalid
}

// HTTPManifestFetcher fetches dapp manifests over HTTPS with a bounded size.
type HTTPManifestFetcher struct {
	client *http.Client
}

// NewHTTPManifestFetcher returns the default fetcher.
func NewHTTPManifestFetcher() *HTTPManifestFetcher {
	return &HTTPManifestFetcher{client: &http.Client{Timeout: 10 * time.Second}}
}

// FetchManifest reads {url,name,iconUrl} from a dapp manifest.
func (f *HTTPManifestFetcher) FetchManifest(ctx context.Context, manifestURL string) (domain.TonConnectManifest, error) {
	if f == nil || f.client == nil || !validManifestURL(manifestURL) {
		return domain.TonConnectManifest{}, domain.ErrTonConnectManifestInvalid
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, manifestURL, nil)
	if err != nil {
		return domain.TonConnectManifest{}, err
	}
	resp, err := f.client.Do(req)
	if err != nil {
		return domain.TonConnectManifest{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return domain.TonConnectManifest{}, fmt.Errorf("%w: status %d", domain.ErrTonConnectManifestInvalid, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, domain.MaxTonConnectManifestBytes+1))
	if err != nil || len(data) > domain.MaxTonConnectManifestBytes {
		return domain.TonConnectManifest{}, domain.ErrTonConnectManifestInvalid
	}
	var raw struct {
		URL     string `json:"url"`
		Name    string `json:"name"`
		IconURL string `json:"iconUrl"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return domain.TonConnectManifest{}, domain.ErrTonConnectManifestInvalid
	}
	if raw.Name == "" || !validManifestURL(raw.URL) {
		return domain.TonConnectManifest{}, domain.ErrTonConnectManifestInvalid
	}
	manifest := domain.TonConnectManifest{URL: raw.URL, Name: raw.Name, IconURL: raw.IconURL}
	return manifest, nil
}
