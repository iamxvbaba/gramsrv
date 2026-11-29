package paymentproviders

import "strings"

// kvPart is one "key=value" chunk of a signature string.
type kvPart struct {
	key   string
	value string
}

// kvSignature joins non-empty "key=value" chunks (no separator) and
// HMAC-SHA256s them, the convention Jupiter and Donut share.
func kvSignature(secret string, parts []kvPart) string {
	var sb strings.Builder
	for _, part := range parts {
		value := strings.TrimSpace(part.value)
		if value == "" {
			continue
		}
		sb.WriteString(part.key)
		sb.WriteByte('=')
		sb.WriteString(value)
	}
	return hmacSHA256Hex([]byte(secret), []byte(sb.String()))
}

func boolString(value bool) string {
	if value {
		return "true"
	}
	return "false"
}
