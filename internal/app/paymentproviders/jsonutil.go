package paymentproviders

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// marshalCompact serializes a value without HTML escaping, matching the
// Python json.dumps(..., separators=(',', ':'), ensure_ascii=False) form the
// gateways sign. Map keys are emitted in sorted order by encoding/json.
func marshalCompact(v any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return strings.TrimRight(buf.String(), "\n"), nil
}

func jsonStringNoHTML(s string) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	return strings.TrimRight(buf.String(), "\n")
}

type orderedPair struct {
	key   string
	value json.RawMessage
}

// orderedPairs decodes a JSON object preserving key order, which one gateway
// requires to re-derive its callback signature.
func orderedPairs(raw []byte) ([]orderedPair, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return nil, fmt.Errorf("expected JSON object")
	}
	pairs := make([]orderedPair, 0, 8)
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, ok := keyTok.(string)
		if !ok {
			return nil, fmt.Errorf("expected string key")
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return nil, err
		}
		var compact bytes.Buffer
		if err := json.Compact(&compact, value); err != nil {
			return nil, err
		}
		pairs = append(pairs, orderedPair{key: key, value: json.RawMessage(compact.Bytes())})
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	return pairs, nil
}

func marshalOrderedPairs(pairs []orderedPair) string {
	var sb strings.Builder
	sb.WriteByte('{')
	for i, p := range pairs {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteString(jsonStringNoHTML(p.key))
		sb.WriteByte(':')
		sb.Write(p.value)
	}
	sb.WriteByte('}')
	return sb.String()
}
