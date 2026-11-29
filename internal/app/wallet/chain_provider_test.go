package wallet

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"telesrv/internal/ton"
)

type stubProvider struct {
	calls int
	out   string
	err   error
}

func (s *stubProvider) Perform(context.Context, string, *string, *string) (string, error) {
	s.calls++
	return s.out, s.err
}

func TestChainProviderServesBalanceFromChain(t *testing.T) {
	chain := &fakeChain{account: ton.Account{Active: true, BalanceNanoton: 1234}}
	p := NewChainProvider(chain, nil)
	query := "address=" + recipientAddress()
	out, err := p.Perform(context.Background(), "/api/v2/getAddressBalance", &query, nil)
	if err != nil {
		t.Fatalf("Perform: %v", err)
	}
	var decoded struct {
		OK     bool   `json:"ok"`
		Result string `json:"result"`
	}
	if err := json.Unmarshal([]byte(out), &decoded); err != nil {
		t.Fatalf("decode %q: %v", out, err)
	}
	if !decoded.OK || decoded.Result != "1234" {
		t.Fatalf("balance response = %s", out)
	}
}

func TestChainProviderServesAddressInformation(t *testing.T) {
	chain := &fakeChain{account: ton.Account{Active: true, BalanceNanoton: 77}}
	p := NewChainProvider(chain, nil)
	query := "address=" + recipientAddress()
	out, err := p.Perform(context.Background(), "/api/v2/getAddressInformation", &query, nil)
	if err != nil {
		t.Fatalf("Perform: %v", err)
	}
	var decoded struct {
		OK     bool `json:"ok"`
		Result struct {
			Balance string `json:"balance"`
			State   string `json:"state"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(out), &decoded); err != nil {
		t.Fatalf("decode %q: %v", out, err)
	}
	if !decoded.OK || decoded.Result.Balance != "77" || decoded.Result.State != "active" {
		t.Fatalf("information response = %s", out)
	}

	inactive := NewChainProvider(&fakeChain{account: ton.Account{Active: false, BalanceNanoton: 0}}, nil)
	out, err = inactive.Perform(context.Background(), "/api/v2/getAddressInformation", &query, nil)
	if err != nil {
		t.Fatalf("Perform inactive: %v", err)
	}
	if !strings.Contains(out, `"state":"uninitialized"`) {
		t.Fatalf("inactive state not reported: %s", out)
	}
}

func TestChainProviderServesJSONRPC(t *testing.T) {
	chain := &fakeChain{account: ton.Account{Active: true, BalanceNanoton: 500}, seqno: 5}
	p := NewChainProvider(chain, nil)
	address := recipientAddress()

	payload := `{"jsonrpc":"2.0","id":17,"method":"getAddressBalance","params":{"address":"` + address + `"}}`
	out, err := p.Perform(context.Background(), "/api/v2/jsonRPC", nil, &payload)
	if err != nil {
		t.Fatalf("jsonRPC balance: %v", err)
	}
	var balance struct {
		ID     int    `json:"id"`
		Result string `json:"result"`
	}
	if err := json.Unmarshal([]byte(out), &balance); err != nil {
		t.Fatalf("decode %q: %v", out, err)
	}
	if balance.ID != 17 || balance.Result != "500" {
		t.Fatalf("jsonRPC balance = %s", out)
	}

	payload = `{"jsonrpc":"2.0","id":18,"method":"runGetMethod","params":{"address":"` + address + `","method":"seqno","stack":[]}}`
	out, err = p.Perform(context.Background(), "/api/v2/jsonRPC", nil, &payload)
	if err != nil {
		t.Fatalf("jsonRPC runGetMethod: %v", err)
	}
	var method struct {
		Result struct {
			ExitCode int             `json:"exit_code"`
			Stack    [][]interface{} `json:"stack"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(out), &method); err != nil {
		t.Fatalf("decode %q: %v", out, err)
	}
	if method.Result.ExitCode != 0 || len(method.Result.Stack) != 1 || method.Result.Stack[0][1] != "0x5" {
		t.Fatalf("runGetMethod response = %s", out)
	}
}

func TestChainProviderUnsupportedRPCMethodIsAnErrorObject(t *testing.T) {
	p := NewChainProvider(&fakeChain{}, nil)
	payload := `{"jsonrpc":"2.0","id":1,"method":"sendBoc","params":{}}`
	out, err := p.Perform(context.Background(), "/api/v2/jsonRPC", nil, &payload)
	if err != nil {
		t.Fatalf("unsupported method must be answered, not fail: %v", err)
	}
	if !strings.Contains(out, `"code":-32601`) || !strings.Contains(out, `"id":1`) {
		t.Fatalf("error object = %s", out)
	}
}

func TestChainProviderFallsBackToHTTPProvider(t *testing.T) {
	fallback := &stubProvider{out: `{"ok":true,"result":"http"}`}
	chain := &fakeChain{account: ton.Account{Active: true, BalanceNanoton: 1}}
	p := NewChainProvider(chain, fallback)
	out, err := p.Perform(context.Background(), "/api/v3/transactions", nil, nil)
	if err != nil || out != fallback.out || fallback.calls != 1 {
		t.Fatalf("fallback out=%q err=%v calls=%d", out, err, fallback.calls)
	}
	// A chain-served endpoint must not touch the fallback.
	query := "address=" + recipientAddress()
	if _, err := p.Perform(context.Background(), "/api/v2/getAddressBalance", &query, nil); err != nil {
		t.Fatalf("chain endpoint: %v", err)
	}
	if fallback.calls != 1 {
		t.Fatalf("fallback called for a chain-served endpoint: %d", fallback.calls)
	}
}

func TestChainProviderInvalidInputFailsClosed(t *testing.T) {
	p := NewChainProvider(&fakeChain{}, nil)
	if _, err := p.Perform(context.Background(), "/api/v2/getAddressBalance", nil, nil); !errors.Is(err, ErrProviderRequest) {
		t.Fatalf("missing query err = %v, want ErrProviderRequest", err)
	}
	query := "address=not-an-address"
	if _, err := p.Perform(context.Background(), "/api/v2/getAddressBalance", &query, nil); !errors.Is(err, ErrProviderRequest) {
		t.Fatalf("bad address err = %v, want ErrProviderRequest", err)
	}
	payload := `not-json`
	if _, err := p.Perform(context.Background(), "/api/v2/jsonRPC", nil, &payload); !errors.Is(err, ErrProviderRequest) {
		t.Fatalf("bad jsonRPC body err = %v, want ErrProviderRequest", err)
	}
	// Without a chain or fallback an unknown endpoint is unavailable, not faked.
	none := NewChainProvider(nil, nil)
	if _, err := none.Perform(context.Background(), "/api/v3/transactions", nil, nil); !errors.Is(err, ErrProviderUnavailable) {
		t.Fatalf("no provider err = %v, want ErrProviderUnavailable", err)
	}
}
