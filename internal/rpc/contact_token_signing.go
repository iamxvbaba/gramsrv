package rpc

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"telesrv/internal/domain"
)

const (
	contactTokenLifetimeSeconds = 3600
	maxContactTokenLifetime     = 24 * 3600
	maxContactTokenLength       = 512
)

var errContactTokenInvalid = errors.New("contact token invalid")

func (r *Router) signContactToken(userID, expires int64) (string, error) {
	if r == nil || userID <= 0 || len(r.contactTokenSigningKey) == 0 {
		return "", errContactTokenInvalid
	}
	payload := base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf("contact:%d:%d", userID, expires)))
	mac := hmac.New(sha256.New, r.contactTokenSigningKey)
	mac.Write([]byte(payload))
	signature := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return payload + "." + signature, nil
}

type adminUserByIDResolver interface {
	AdminUser(ctx context.Context, userID int64) (domain.User, bool, error)
}

// ResolveContactToken verifies an exported contact token and returns its
// target user ID when the user still exists. It backs the public
// /contact/{token} landing page and uses a viewer-independent base-user lookup
// so anonymous requests never project the target through a zero viewer.
func (r *Router) ResolveContactToken(ctx context.Context, token string) (int64, bool, error) {
	targetID, err := r.verifyContactToken(token, r.clock.Now().Unix())
	if err != nil {
		return 0, false, nil
	}
	if r.deps.Users == nil {
		return 0, false, nil
	}
	var (
		u     domain.User
		found bool
	)
	if resolver, ok := r.deps.Users.(adminUserByIDResolver); ok {
		u, found, err = resolver.AdminUser(ctx, targetID)
	} else {
		u, found, err = r.deps.Users.ByID(ctx, targetID, targetID)
	}
	if err != nil {
		return 0, false, err
	}
	if !found || u.ID == 0 || u.Deleted {
		return 0, false, nil
	}
	return u.ID, true, nil
}

func (r *Router) verifyContactToken(token string, now int64) (int64, error) {
	token = strings.TrimSpace(token)
	if r == nil || token == "" || len(token) > maxContactTokenLength || len(r.contactTokenSigningKey) == 0 {
		return 0, errContactTokenInvalid
	}
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return 0, errContactTokenInvalid
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return 0, errContactTokenInvalid
	}
	mac := hmac.New(sha256.New, r.contactTokenSigningKey)
	mac.Write([]byte(parts[0]))
	if !hmac.Equal(signature, mac.Sum(nil)) {
		return 0, errContactTokenInvalid
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return 0, errContactTokenInvalid
	}
	fields := strings.Split(string(raw), ":")
	if len(fields) != 3 || fields[0] != "contact" {
		return 0, errContactTokenInvalid
	}
	targetID, err1 := strconv.ParseInt(fields[1], 10, 64)
	expires, err2 := strconv.ParseInt(fields[2], 10, 64)
	if err1 != nil || err2 != nil || targetID <= 0 || expires <= now || expires > now+maxContactTokenLifetime {
		return 0, errContactTokenInvalid
	}
	return targetID, nil
}
