package paymentproviders

import (
	"sort"
	"strings"
)

// fkSignature is the API-mode HMAC-SHA256 used by Freekassa and Kassa AI: values
// of the sorted keys joined with '|'.
func sortStrings(values []string) { sort.Strings(values) }

func fkSignature(apiKey string, params map[string]any) string {
	keys := make([]string, 0, len(params))
	for key := range params {
		if key != "signature" {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	values := make([]string, 0, len(keys))
	for _, key := range keys {
		values = append(values, anyString(params[key]))
	}
	return hmacSHA256Hex([]byte(apiKey), []byte(strings.Join(values, "|")))
}
