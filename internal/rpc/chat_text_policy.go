package rpc

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"math"
	"strings"
	"sync"
	"time"

	"telesrv/internal/domain"

	"go.uber.org/zap"
)

// Chat text content policy. Plain chat messages are the second channel the
// encryption tool uses: public keys and join proofs travel as ordinary text.
// The markers below have no legitimate use; bare base64 SubjectPublicKeyInfo
// keys are blocked too. Armored keys and opaque-token-dominated messages are
// only logged.

// chatTextBlockedMarkers are best-effort indicators of one specific
// client-side encryption tool. The list is expected to rotate; the structural
// checks (bare public keys, opaque tokens) are the durable part.
var chatTextBlockedMarkers = []string{
	"AliceAvatarHello1:",
	"AliceJoinProof2:",
	"AliceAvatarRevoke1",
	"ALICE8W.",
	"ALICE_AUTO_WELCOME_V1",
}

// publicKeyOIDs are DER OID byte sequences that identify a SubjectPublicKeyInfo
// algorithm. Matching them inside a base64-decoded token catches bare EC, RSA
// and Ed/X keys regardless of curve.
var publicKeyOIDs = [][]byte{
	{0x2A, 0x86, 0x48, 0x86, 0xF7, 0x0D, 0x01, 0x01, 0x01}, // rsaEncryption
	{0x2A, 0x86, 0x48, 0xCE, 0x3D, 0x02, 0x01},             // ecPublicKey
	{0x2B, 0x65, 0x70}, // Ed25519
	{0x2B, 0x65, 0x6E}, // X25519
	{0x2B, 0x65, 0x71}, // Ed448
	{0x2B, 0x65, 0x6F}, // X448
}

type chatTextVerdict int

const (
	chatTextOK chatTextVerdict = iota
	chatTextBlocked
	chatTextFlagged
)

// classifyChatText inspects one plain message body.
func classifyChatText(text string) (chatTextVerdict, string) {
	if strings.TrimSpace(text) == "" {
		return chatTextOK, ""
	}
	for _, marker := range chatTextBlockedMarkers {
		if strings.Contains(text, marker) {
			return chatTextBlocked, "encryption tool marker"
		}
	}
	if key := findBarePublicKey(text); key {
		return chatTextBlocked, "bare public key"
	}
	if containsArmoredKey(text) {
		return chatTextFlagged, "armored key"
	}
	if opaqueTokenDominated(text) {
		return chatTextFlagged, "opaque token"
	}
	return chatTextOK, ""
}

func isBase64Byte(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '+' || b == '/' || b == '-' || b == '_' || b == '='
}

const (
	keyTokenMinLen = 40
	keyTokenMaxLen = 8192
)

func findBarePublicKey(text string) bool {
	fields := strings.Fields(text)
	for _, field := range fields {
		token := strings.Trim(field, ".,:;!?()[]{}<>\"'`")
		if len(token) < keyTokenMinLen || len(token) > keyTokenMaxLen {
			continue
		}
		allBase64 := true
		for i := 0; i < len(token); i++ {
			if !isBase64Byte(token[i]) {
				allBase64 = false
				break
			}
		}
		if !allBase64 {
			continue
		}
		for _, enc := range []*base64.Encoding{
			base64.StdEncoding, base64.RawStdEncoding,
			base64.URLEncoding, base64.RawURLEncoding,
		} {
			decoded, err := enc.DecodeString(token)
			if err != nil || len(decoded) < 30 {
				continue
			}
			for _, oid := range publicKeyOIDs {
				if bytes.Contains(decoded, oid) {
					return true
				}
			}
		}
	}
	return false
}

func containsArmoredKey(text string) bool {
	if !strings.Contains(text, "-----BEGIN") {
		return false
	}
	for _, marker := range []string{"PUBLIC KEY", "PRIVATE KEY", "PGP", "CERTIFICATE"} {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

// opaqueTokenDominated reports whether at least 60% of the message body (and at
// least 40 characters) consists of high-entropy token fields. URLs are ignored.
func opaqueTokenDominated(text string) bool {
	if len(text) < keyTokenMinLen {
		return false
	}
	opaque := 0
	for _, field := range strings.Fields(text) {
		token := strings.Trim(field, ".,:;!?()[]{}<>\"'`")
		if len(token) < keyTokenMinLen || isURL(token) {
			continue
		}
		if tokenEntropy(token) >= 4.2 && tokenCharClasses(token) >= 2 {
			opaque += len(token)
		}
	}
	return opaque >= keyTokenMinLen && float64(opaque) >= 0.6*float64(len(text))
}

func isURL(token string) bool {
	lower := strings.ToLower(token)
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "tg://") || strings.Contains(lower, "://")
}

func tokenEntropy(token string) float64 {
	var counts [256]int
	for i := 0; i < len(token); i++ {
		counts[token[i]]++
	}
	n := float64(len(token))
	var h float64
	for _, c := range counts {
		if c == 0 {
			continue
		}
		p := float64(c) / n
		h -= p * math.Log2(p)
	}
	return h
}

func tokenCharClasses(token string) int {
	var lower, upper, digit, symbol bool
	for i := 0; i < len(token); i++ {
		c := token[i]
		switch {
		case c >= 'a' && c <= 'z':
			lower = true
		case c >= 'A' && c <= 'Z':
			upper = true
		case c >= '0' && c <= '9':
			digit = true
		default:
			symbol = true
		}
	}
	n := 0
	for _, b := range []bool{lower, upper, digit, symbol} {
		if b {
			n++
		}
	}
	return n
}

// autoFlagger throttles automatic moderation reports: immediately on a blocked
// hit, otherwise after three flagged hits, and at most once per user per 24h.
type autoFlagger struct {
	mu    sync.Mutex
	state map[int64]*autoFlaggerState
}

type autoFlaggerState struct {
	hits       int
	lastSeen   time.Time
	lastReport time.Time
}

const (
	autoFlaggerWindow = 24 * time.Hour
	// autoFlaggerMaxUsers bounds the per-user throttle map: an arbitrarily long
	// stream of distinct flagged senders must not grow it without limit.
	autoFlaggerMaxUsers = 100_000
)

func (r *Router) chatTextPolicy() string {
	if r == nil {
		return "off"
	}
	return strings.ToLower(strings.TrimSpace(r.cfg.ChatTextPolicy))
}

// checkChatTextPolicy applies the configured chat-text policy to a plain
// message body and records auto-moderation hits.
func (r *Router) checkChatTextPolicy(ctx context.Context, text string) error {
	policy := r.chatTextPolicy()
	if policy == "" || policy == "off" {
		return nil
	}
	verdict, reason := classifyChatText(text)
	if verdict == chatTextOK {
		return nil
	}
	userID, _ := UserIDFrom(ctx)
	blocked := verdict == chatTextBlocked && policy == "block"
	r.logContentPolicyHit(ctx, userID, "chat_text", reason, blocked)
	if verdict == chatTextBlocked {
		r.noteContentPolicyHit(ctx, userID, "chat_text", reason, true)
	} else {
		r.noteContentPolicyHit(ctx, userID, "chat_text", reason, false)
	}
	if blocked {
		return messageContentBlockedErr()
	}
	return nil
}

// rejectBotAPIText applies the chat-text policy to a Bot API message body. The
// gateway reports rejection through its string error convention.
func (r *Router) rejectBotAPIText(ctx context.Context, botID int64, text string) error {
	policy := r.chatTextPolicy()
	if policy == "" || policy == "off" {
		return nil
	}
	verdict, reason := classifyChatText(text)
	if verdict == chatTextOK {
		return nil
	}
	blocked := verdict == chatTextBlocked && policy == "block"
	r.logContentPolicyHit(ctx, botID, "chat_text", reason, blocked)
	r.noteContentPolicyHit(ctx, botID, "chat_text", reason, verdict == chatTextBlocked)
	if blocked {
		return errors.New("MESSAGE_CONTENT_BLOCKED")
	}
	return nil
}

func (r *Router) logContentPolicyHit(ctx context.Context, userID int64, category, reason string, blocked bool) {
	if r == nil || r.log == nil {
		return
	}
	fields := append(r.contextLogFields(ctx),
		zap.String("category", category),
		zap.String("reason", reason),
		zap.Bool("blocked", blocked),
		zap.Int64("user_id", userID),
	)
	r.log.Warn("chat text content policy hit", fields...)
}

func (r *Router) noteContentPolicyHit(ctx context.Context, userID int64, category, reason string, immediate bool) {
	if r == nil || !r.cfg.ContentPolicyAutoReport || userID == 0 || r.deps.Moderation == nil {
		return
	}
	now := r.clock.Now()
	r.contentAutoReport.mu.Lock()
	if r.contentAutoReport.state == nil {
		r.contentAutoReport.state = make(map[int64]*autoFlaggerState)
	}
	if len(r.contentAutoReport.state) >= autoFlaggerMaxUsers {
		r.pruneAutoFlaggerLocked(now)
	}
	st := r.contentAutoReport.state[userID]
	if st == nil {
		st = &autoFlaggerState{}
		r.contentAutoReport.state[userID] = st
	}
	st.lastSeen = now
	st.hits++
	shouldReport := immediate || st.hits >= 3
	if shouldReport && !st.lastReport.IsZero() && now.Sub(st.lastReport) < autoFlaggerWindow {
		shouldReport = false
	}
	if shouldReport {
		st.lastReport = now
		st.hits = 0
	}
	r.contentAutoReport.mu.Unlock()
	if !shouldReport {
		return
	}
	target := domain.Peer{Type: domain.PeerTypeUser, ID: userID}
	_, _, err := r.deps.Moderation.ReportPeer(ctx, userID, domain.ModerationSourceAccountPeer, target,
		domain.ModerationReasonOther, "auto_content_policy", category+": "+reason, now)
	if err != nil && r.log != nil {
		r.log.Warn("auto content-policy report failed", append(r.contextLogFields(ctx), zap.Error(err))...)
	}
}

// pruneAutoFlaggerLocked drops idle entries. If the map is still at capacity it
// evicts the single least-recently-seen sender rather than clearing every entry,
// so a flood of new senders cannot wipe the throttle state of everyone else.
func (r *Router) pruneAutoFlaggerLocked(now time.Time) {
	for id, st := range r.contentAutoReport.state {
		if now.Sub(st.lastSeen) >= autoFlaggerWindow {
			delete(r.contentAutoReport.state, id)
		}
	}
	if len(r.contentAutoReport.state) < autoFlaggerMaxUsers {
		return
	}
	var oldestID int64
	var oldestSeen time.Time
	for id, st := range r.contentAutoReport.state {
		if oldestID == 0 || st.lastSeen.Before(oldestSeen) {
			oldestID, oldestSeen = id, st.lastSeen
		}
	}
	if oldestID != 0 {
		delete(r.contentAutoReport.state, oldestID)
	}
}
