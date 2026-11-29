package wallet

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"

	"telesrv/internal/ton"
)

// chainProviderTimeout bounds one chain-backed toncenter call. The RPC layer
// already applies its own request timeout; this is the provider boundary.
const chainProviderTimeout = 15 * time.Second

// errRPCMethodUnsupported marks a JSON-RPC method this provider does not serve,
// so the caller answers with a JSON-RPC error object instead of failing the
// whole request.
var errRPCMethodUnsupported = errors.New("wallet chain provider: unsupported json-rpc method")

// ChainProvider serves the part of the toncenter API the in-app wallet needs
// directly from the configured TON chain.
//
// Enabling the real network must not leave toncenter.performApiRequest answering
// WALLET_PROVIDER_UNAVAILABLE: the client polls it on the Money screen and can
// read a failure as the provider being down. The endpoints it reads are the
// account ones (balance/state/seqno), which the chain client already knows how
// to answer; everything else is delegated to the optional HTTP provider, so a
// deployment that configured an API key keeps the full passthrough.
type ChainProvider struct {
	chain    ton.Chain
	fallback Provider
	timeout  time.Duration
}

var _ Provider = (*ChainProvider)(nil)

// NewChainProvider wraps the chain as the wallet's provider. fallback may be
// nil; when it is, an endpoint the chain cannot answer reports
// ErrProviderUnavailable rather than fabricating a result.
func NewChainProvider(chain ton.Chain, fallback Provider) *ChainProvider {
	return &ChainProvider{chain: chain, fallback: fallback, timeout: chainProviderTimeout}
}

// Perform answers a toncenter path from the chain when it can, otherwise from
// the fallback provider. A chain failure is reported as ErrProviderUnavailable
// (a real outage); an unsupported endpoint is delegated, never guessed.
func (p *ChainProvider) Perform(ctx context.Context, endpoint string, query, payload *string) (string, error) {
	if p == nil {
		return "", ErrProviderUnavailable
	}
	if p.chain != nil {
		callCtx, cancel := context.WithTimeout(ctx, p.timeout)
		defer cancel()
		out, handled, err := p.serveChain(callCtx, endpoint, query, payload)
		if handled {
			return out, err
		}
	}
	if p.fallback != nil {
		return p.fallback.Perform(ctx, endpoint, query, payload)
	}
	return "", ErrProviderUnavailable
}

// serveChain reports handled=false for an endpoint it does not know, so the
// caller can fall back instead of failing.
func (p *ChainProvider) serveChain(ctx context.Context, endpoint string, query, payload *string) (string, bool, error) {
	switch endpoint {
	case "/api/v2/getAddressBalance", "/api/v2/getAddressInformation",
		"/api/v2/getExtendedAddressInformation", "/api/v2/getWalletInformation":
		address, err := addressFromQuery(query)
		if err != nil {
			return "", true, err
		}
		result, err := p.resultFor(ctx, address, endpointKind(endpoint))
		if err != nil {
			return "", true, err
		}
		out, err := marshalJSON(okResult(result))
		return out, true, err
	case "/api/v2/jsonRPC":
		return p.jsonRPC(ctx, payload)
	}
	return "", false, nil
}

func endpointKind(endpoint string) string {
	switch endpoint {
	case "/api/v2/getAddressBalance":
		return "balance"
	case "/api/v2/getExtendedAddressInformation":
		return "extended"
	case "/api/v2/getWalletInformation":
		return "wallet"
	}
	return "information"
}

// resultFor resolves the toncenter "result" value for one address. The balance
// endpoints return a decimal string (matching toncenter); the account endpoints
// return an object.
func (p *ChainProvider) resultFor(ctx context.Context, address, kind string) (any, error) {
	account, err := p.chain.Account(ctx, address)
	if err != nil {
		return nil, ErrProviderUnavailable
	}
	balance := strconv.FormatInt(account.BalanceNanoton, 10)
	state := "uninitialized"
	if account.Active {
		state = "active"
	}
	switch kind {
	case "balance":
		return balance, nil
	case "information":
		return map[string]any{
			"@type":               "raw.fullAccountState",
			"balance":             balance,
			"state":               state,
			"code":                "",
			"data":                "",
			"frozen_hash":         "",
			"last_transaction_id": emptyTransactionID(),
			"block_id":            emptyBlockID(),
			"sync_utime":          time.Now().Unix(),
		}, nil
	case "extended":
		return map[string]any{
			"@type":      "fullAccountState",
			"address":    map[string]any{"@type": "accountAddress", "account_address": address},
			"balance":    balance,
			"revision":   0,
			"sync_utime": time.Now().Unix(),
			"account_state": map[string]any{
				"@type":               "raw.accountState",
				"code":                "",
				"data":                "",
				"frozen_hash":         "",
				"last_transaction_id": emptyTransactionID(),
			},
		}, nil
	case "wallet":
		var seqno uint32
		if account.Active {
			if n, seqErr := p.chain.Seqno(ctx, address); seqErr == nil {
				seqno = n
			}
		}
		return map[string]any{
			"wallet":              account.Active,
			"balance":             balance,
			"account_state":       state,
			"seqno":               seqno,
			"last_transaction_id": emptyTransactionID(),
		}, nil
	}
	return nil, ErrProviderRequest
}

func (p *ChainProvider) jsonRPC(ctx context.Context, payload *string) (string, bool, error) {
	if payload == nil {
		return "", true, ErrProviderRequest
	}
	var request struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal([]byte(*payload), &request); err != nil {
		return "", true, ErrProviderRequest
	}
	id := request.ID
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	result, err := p.rpcResult(ctx, request.Method, request.Params)
	switch {
	case err == nil:
		out, mErr := marshalJSON(rpcResult(id, result))
		return out, true, mErr
	case errors.Is(err, errRPCMethodUnsupported):
		out, mErr := marshalJSON(rpcError(id, -32601, "method not supported: "+request.Method))
		return out, true, mErr
	case errors.Is(err, ErrProviderRequest):
		out, mErr := marshalJSON(rpcError(id, -32602, "invalid params"))
		return out, true, mErr
	default:
		// A real chain outage: let the RPC layer report the provider as down.
		return "", true, ErrProviderUnavailable
	}
}

func (p *ChainProvider) rpcResult(ctx context.Context, method string, params json.RawMessage) (any, error) {
	var call struct {
		Address string `json:"address"`
		Method  string `json:"method"`
	}
	_ = json.Unmarshal(params, &call)
	switch method {
	case "getAddressBalance", "getAddressInformation", "getExtendedAddressInformation", "getWalletInformation":
		address, err := normalizeAddress(call.Address)
		if err != nil {
			return nil, err
		}
		return p.resultFor(ctx, address, rpcKind(method))
	case "runGetMethod":
		if !strings.EqualFold(strings.TrimSpace(call.Method), "seqno") {
			return nil, errRPCMethodUnsupported
		}
		address, err := normalizeAddress(call.Address)
		if err != nil {
			return nil, err
		}
		account, err := p.chain.Account(ctx, address)
		if err != nil {
			return nil, ErrProviderUnavailable
		}
		var seqno uint32
		if account.Active {
			if n, seqErr := p.chain.Seqno(ctx, address); seqErr == nil {
				seqno = n
			}
		}
		return map[string]any{
			"gas_used":  0,
			"exit_code": 0,
			"stack":     []any{[]any{"num", "0x" + strconv.FormatUint(uint64(seqno), 16)}},
		}, nil
	}
	return nil, errRPCMethodUnsupported
}

func rpcKind(method string) string {
	switch method {
	case "getAddressBalance":
		return "balance"
	case "getExtendedAddressInformation":
		return "extended"
	case "getWalletInformation":
		return "wallet"
	}
	return "information"
}

func addressFromQuery(query *string) (string, error) {
	if query == nil {
		return "", ErrProviderRequest
	}
	values, err := url.ParseQuery(*query)
	if err != nil {
		return "", ErrProviderRequest
	}
	return normalizeAddress(values.Get("address"))
}

func normalizeAddress(raw string) (string, error) {
	address, err := ton.ParseAddress(strings.TrimSpace(raw))
	if err != nil {
		return "", ErrProviderRequest
	}
	return address.String(), nil
}

func okResult(result any) map[string]any {
	return map[string]any{"ok": true, "result": result}
}

func emptyTransactionID() map[string]any {
	return map[string]any{"@type": "internal.transactionId", "lt": "0", "hash": ""}
}

func emptyBlockID() map[string]any {
	return map[string]any{
		"@type": "ton.blockIdExt", "workchain": 0, "shard": "0", "seqno": 0,
		"root_hash": "", "file_hash": "",
	}
}

func rpcResult(id json.RawMessage, result any) map[string]any {
	return map[string]any{"jsonrpc": "2.0", "id": id, "result": result}
}

func rpcError(id json.RawMessage, code int, message string) map[string]any {
	return map[string]any{
		"jsonrpc": "2.0", "id": id,
		"error": map[string]any{"code": code, "message": message},
	}
}

func marshalJSON(value any) (string, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return "", ErrProviderResponse
	}
	return string(data), nil
}
