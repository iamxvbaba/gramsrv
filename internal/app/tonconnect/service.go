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
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"

	"go.uber.org/zap"

	"telesrv/internal/domain"
	"telesrv/internal/geoip"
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
	id, err := newSessionID()
	if err != nil {
		return domain.TonConnectSession{}, err
	}
	session := domain.TonConnectSession{
		ID:           id,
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
	// A connected session must not silently re-key: that would let a second key
	// take over a session the user already approved.
	if !session.Pending || len(session.PublicKey) > 0 {
		return domain.TonConnectSession{}, domain.ErrTonConnectInputInvalid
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
	if msgID <= 0 || len(answer) > domain.MaxTonConnectBodyBytes {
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
// it; the session id is the capability the wallet client shared with the dapp,
// and the caller must also name the session's dapp client id. Closed or
// aged-out sessions are refused.
func (s *Service) EnqueueRequest(ctx context.Context, sessionID int64, dappClientID, appRequestID string, body []byte, expires time.Time, topic string) (domain.TonConnectRequest, error) {
	if sessionID <= 0 || len(body) == 0 || len(body) > domain.MaxTonConnectBodyBytes {
		return domain.TonConnectRequest{}, domain.ErrTonConnectInputInvalid
	}
	session, err := s.bridgeSession(ctx, sessionID, dappClientID)
	if err != nil {
		return domain.TonConnectRequest{}, err
	}
	return s.store.EnqueueRequest(ctx, domain.TonConnectRequest{
		SessionID:    session.ID,
		AppRequestID: appRequestID,
		Body:         body,
		Expires:      expires,
		Topic:        topic,
		Created:      s.now().UTC(),
	})
}

// Requests returns a session's live requests (used by the bridge to poll
// answers). Expired requests are omitted.
func (s *Service) Requests(ctx context.Context, sessionID int64, dappClientID string) ([]domain.TonConnectRequest, error) {
	session, err := s.bridgeSession(ctx, sessionID, dappClientID)
	if err != nil {
		return nil, err
	}
	requests, err := s.store.RequestsBySession(ctx, session.ID)
	if err != nil {
		return nil, err
	}
	now := s.now()
	out := make([]domain.TonConnectRequest, 0, len(requests))
	for _, request := range requests {
		if request.Pending() && request.Expired(now) {
			continue
		}
		out = append(out, request)
	}
	return out, nil
}

// bridgeSession resolves a bridge capability and enforces the session's liveness
// and dapp binding. The id is a random 53-bit value the wallet client shares with
// the dapp; the dapp_client_id check keeps a leaked id from being replayed by
// another app.
func (s *Service) bridgeSession(ctx context.Context, sessionID int64, dappClientID string) (domain.TonConnectSession, error) {
	if sessionID <= 0 || dappClientID == "" {
		return domain.TonConnectSession{}, domain.ErrTonConnectSessionNotFound
	}
	session, found, err := s.store.SessionByID(ctx, sessionID)
	if err != nil {
		return domain.TonConnectSession{}, err
	}
	if !found || session.DappClientID != dappClientID {
		return domain.TonConnectSession{}, domain.ErrTonConnectSessionNotFound
	}
	if session.Closed {
		return domain.TonConnectSession{}, domain.ErrTonConnectClosed
	}
	if !session.Date.IsZero() && !s.now().Before(session.Date.Add(domain.TonConnectSessionTTL)) {
		return domain.TonConnectSession{}, domain.ErrTonConnectSessionNotFound
	}
	return session, nil
}

// sessionIDMask keeps the id within 2^53-1, the largest integer JavaScript
// represents exactly. The id doubles as the bridge capability, and a dapp is a
// web page: a wider id would be rounded by JSON.parse and could never be
// presented back. 53 bits (~9e15) stays unguessable next to the dapp client id
// binding and the bridge's per-IP rate limit.
const sessionIDMask = 1<<53 - 1

// newSessionID returns a random positive 53-bit id. It is not a sequence: the id
// is the bridge capability, so it must not be enumerable.
func newSessionID() (int64, error) {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return 0, err
	}
	id := int64(binary.BigEndian.Uint64(buf[:]) & sessionIDMask)
	if id == 0 {
		id = 1
	}
	return id, nil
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
	// Sessions come newest first. Prefer one that can still take requests, so a
	// closed or aged-out session left behind by the same dapp cannot shadow the
	// live one; fall back to the newest match so the caller still sees its state.
	now := s.now()
	for _, session := range sessions {
		if session.DappClientID != dappClientID || session.Closed {
			continue
		}
		if !session.Date.IsZero() && !now.Before(session.Date.Add(domain.TonConnectSessionTTL)) {
			continue
		}
		return session, true, nil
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
	// Only HTTPS: the manifest is server-fetched from user input, so a plaintext
	// URL would let an on-path attacker substitute the dapp's identity.
	if u.Scheme != "https" || u.Host == "" {
		return false
	}
	return hostIsPublic(u.Hostname())
}

// hostIsPublic rejects manifest hosts that point at the deployment itself or its
// private network. A literal address is checked against the shared special-use
// boundary; a hostname is resolved again at dial time by the fetcher's Control
// hook (DNS rebinding).
func hostIsPublic(host string) bool {
	if host == "" || strings.EqualFold(host, "localhost") {
		return false
	}
	if ip := net.ParseIP(strings.Trim(host, "[]")); ip != nil {
		addr, ok := netip.AddrFromSlice(ip)
		return ok && geoip.IsPublicAddr(addr)
	}
	return true
}

// sameManifestHost reports whether the URL declared in a manifest body is served
// by the same host it was fetched from. TON Connect expects manifest.url to be
// the document's own origin; without this a manifest could claim another dapp's
// URL, which is exactly what messages.acceptUrlAuth binds the login to.
func sameManifestHost(fetchURL, declaredURL string) bool {
	fetch, err := url.Parse(fetchURL)
	if err != nil || fetch.Hostname() == "" {
		return false
	}
	declared, err := url.Parse(declaredURL)
	if err != nil || declared.Hostname() == "" {
		return false
	}
	return strings.EqualFold(fetch.Hostname(), declared.Hostname())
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
	if event.Event != "connect" {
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

// NewHTTPManifestFetcher returns the default fetcher. It never follows a
// redirect and rejects a connection whose resolved address is private, loopback
// or link-local, so a manifest URL cannot be used as an SSRF probe.
func NewHTTPManifestFetcher() *HTTPManifestFetcher {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.DialContext = (&net.Dialer{
		Timeout: 10 * time.Second,
		Control: func(_, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			if !geoip.IsPublicHost(host) {
				return fmt.Errorf("manifest host %s is not public", host)
			}
			return nil
		},
	}).DialContext
	return &HTTPManifestFetcher{client: &http.Client{
		Timeout:       10 * time.Second,
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// FetchManifest reads {url,name,iconUrl} from a dapp manifest. The declared URL
// must be served by the same host the manifest was fetched from.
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
	if raw.Name == "" || !validManifestURL(raw.URL) || !sameManifestHost(manifestURL, raw.URL) {
		return domain.TonConnectManifest{}, domain.ErrTonConnectManifestInvalid
	}
	manifest := domain.TonConnectManifest{URL: raw.URL, Name: raw.Name, IconURL: raw.IconURL}
	return manifest, nil
}
