package paymentproviders

import (
	"encoding/json"
	"net/url"
	"strings"
)

// decodeFields normalizes a webhook body into a flat string map. Some gateways
// POST JSON while others POST application/x-www-form-urlencoded; both shapes
// are accepted so a provider does not have to care. JSON scalars are rendered
// as their JSON text (numbers and booleans keep their spelling).
func decodeFields(body []byte) (map[string]string, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(body, &obj); err == nil && obj != nil {
		out := make(map[string]string, len(obj))
		for key, raw := range obj {
			var s string
			if err := json.Unmarshal(raw, &s); err == nil {
				out[key] = s
				continue
			}
			out[key] = strings.Trim(string(raw), `"`)
		}
		return out, nil
	}
	values, err := url.ParseQuery(string(body))
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(values))
	for key, list := range values {
		if len(list) > 0 {
			out[key] = list[0]
		}
	}
	return out, nil
}
