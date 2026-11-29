package paymentproviders

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// StatusChecker is implemented by providers whose callback is not signed (or
// not trustworthy on its own). After the callback is parsed as paid, the
// service calls Check to re-read the authoritative status from the gateway, so
// a forged callback cannot mark an intent paid.
type StatusChecker interface {
	Check(ctx context.Context, providerPaymentID string) (Callback, error)
}

func newHTTPClient() *http.Client { return &http.Client{Timeout: 15 * time.Second} }

// doRequest performs an HTTP request and returns the status code and a bounded
// body. It never treats a non-2xx as a Go error; callers decide.
func doRequest(ctx context.Context, client *http.Client, method, url string, header http.Header, body []byte) (int, []byte, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, reader)
	if err != nil {
		return 0, nil, err
	}
	for key, values := range header {
		for _, value := range values {
			req.Header.Add(key, value)
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	return resp.StatusCode, raw, nil
}

// requestJSON is a convenience for a JSON request with the common headers.
func requestJSON(ctx context.Context, client *http.Client, method, url string, header http.Header, payload any) (int, []byte, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return 0, nil, err
	}
	if header == nil {
		header = http.Header{}
	}
	if header.Get("Content-Type") == "" {
		header.Set("Content-Type", "application/json")
	}
	return doRequest(ctx, client, method, url, header, body)
}

func hmacSHA256Hex(key, msg []byte) string { return hmacHex(sha256.New, key, msg) }
func hmacSHA1Hex(key, msg []byte) string   { return hmacHex(sha1.New, key, msg) }
func hmacSHA512Hex(key, msg []byte) string { return hmacHex(sha512.New, key, msg) }
func hmacSHA256B64(key, msg []byte) string { return hmacB64(sha256.New, key, msg) }

func hmacHex(newHash func() hash.Hash, key, msg []byte) string {
	mac := hmac.New(newHash, key)
	mac.Write(msg)
	return hex.EncodeToString(mac.Sum(nil))
}

func hmacB64(newHash func() hash.Hash, key, msg []byte) string {
	mac := hmac.New(newHash, key)
	mac.Write(msg)
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func md5Hex(s string) string      { sum := md5.Sum([]byte(s)); return hex.EncodeToString(sum[:]) }
func md5HexUpper(s string) string { return strings.ToUpper(md5Hex(s)) }
func sha1Hex(s string) string     { sum := sha1.Sum([]byte(s)); return hex.EncodeToString(sum[:]) }
func sha256Hex(s string) string   { sum := sha256.Sum256([]byte(s)); return hex.EncodeToString(sum[:]) }

// june is the shape of the JSON number handling some gateways need (send the
// amount as a JSON number, not a quoted string).
func jsonNumberString(decimal string) json.Number {
	return json.Number(strings.TrimSpace(decimal))
}

func headerBasic(username, password string) http.Header {
	h := http.Header{}
	h.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(username+":"+password)))
	h.Set("Content-Type", "application/json")
	return h
}

func headerBearer(token string) http.Header {
	h := http.Header{}
	h.Set("Authorization", "Bearer "+token)
	h.Set("Content-Type", "application/json")
	return h
}

func providerNow() int { return int(time.Now().Unix()) }

// decimalRublesKopeks converts a 2-decimal currency string to integer minor
// units, tolerating an empty or malformed value as zero.
func decimalMinor(amount string) int64 {
	minor, _ := parseMinor(amount)
	return minor
}

func hexDecode(s string) ([]byte, error) { return hex.DecodeString(s) }

// asInt64 coerces a JSON number/string (as decoded into any) to int64.
func asInt64(value any) int64 {
	switch typed := value.(type) {
	case float64:
		return int64(typed)
	case int64:
		return typed
	case int:
		return int64(typed)
	case json.Number:
		n, _ := typed.Int64()
		return n
	case string:
		if f, err := strconv.ParseFloat(strings.TrimSpace(typed), 64); err == nil {
			return int64(f)
		}
	}
	return 0
}

func statusSnippet(status int, body []byte) string {
	return fmt.Sprintf("status %d: %s", status, snippet(body))
}
