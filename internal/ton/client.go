package ton

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"sync"

	"github.com/xssnick/tonutils-go/address"
	"github.com/xssnick/tonutils-go/liteclient"
	"github.com/xssnick/tonutils-go/tlb"
	"github.com/xssnick/tonutils-go/ton"
)

// Account is a point-in-time on-chain view. Active is false for an address that
// has no contract (and therefore no balance to spend); the wallet layer uses
// that to decide whether a transfer must carry the account's StateInit.
type Account struct {
	Active         bool
	BalanceNanoton int64
}

// Chain is the read/submit surface the wallet layer needs, kept as an interface
// so tests and other backends can stand in for the real network.
type Chain interface {
	Network() Network
	Account(ctx context.Context, address string) (Account, error)
	Seqno(ctx context.Context, address string) (uint32, error)
	SendExternal(ctx context.Context, msg *tlb.ExternalMessage) error
}

var _ Chain = (*Client)(nil)

// Client is a lazily connected TON network client. It connects only when a
// method is first called, and Close releases every lite-server connection.
type Client struct {
	cfg Config

	mu     sync.Mutex
	pool   *liteclient.ConnectionPool
	api    ton.APIClientWrapped
	closed bool
}

// NewClient validates the configuration and returns an unconnected client.
func NewClient(cfg Config) (*Client, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &Client{cfg: cfg}, nil
}

// Config returns the immutable configuration the client was built with.
func (c *Client) Config() Config { return c.cfg }

// Network reports the chain this client targets.
func (c *Client) Network() Network {
	if c == nil {
		return ""
	}
	return c.cfg.Network
}

// Close stops the lite-server pool. It is safe to call more than once, and a
// later call reconnects with a fresh pool.
func (c *Client) Close() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	c.closed = true
	if c.pool != nil {
		c.pool.Stop()
	}
	c.pool, c.api = nil, nil
}

func (c *Client) connect(ctx context.Context) (ton.APIClientWrapped, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, ErrUnavailable
	}
	if c.api != nil {
		return c.api, nil
	}
	pool := liteclient.NewConnectionPool()
	connectCtx, cancel := context.WithTimeout(ctx, c.cfg.ConnectTimeout)
	defer cancel()
	if c.cfg.UsePublicPool {
		if err := pool.AddConnectionsFromConfigUrl(connectCtx, c.cfg.ResolvedConfigURL()); err != nil {
			pool.Stop()
			return nil, fmt.Errorf("%w: connect to lite server pool: %v", ErrUnavailable, err)
		}
	}
	for _, ep := range c.cfg.Liteservers {
		if err := pool.AddConnection(connectCtx, ep.Address, ep.PublicKey); err != nil {
			pool.Stop()
			return nil, fmt.Errorf("%w: connect to lite server %s: %v", ErrUnavailable, ep.Address, err)
		}
	}
	var api ton.APIClientWrapped = ton.NewAPIClient(pool, ton.ProofCheckPolicyFast)
	if c.cfg.MaxRetries > 0 {
		api = api.WithRetryTimeout(c.cfg.MaxRetries, c.cfg.RetryTimeout)
	}
	c.pool, c.api = pool, api
	return api, nil
}

// Account reads whether the address has a contract and, when it does, its
// balance.
func (c *Client) Account(ctx context.Context, raw string) (Account, error) {
	addr, err := ParseAddress(raw)
	if err != nil {
		return Account{}, err
	}
	api, err := c.connect(ctx)
	if err != nil {
		return Account{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, c.cfg.RequestTimeout)
	defer cancel()
	block, err := api.CurrentMasterchainInfo(ctx)
	if err != nil {
		return Account{}, fmt.Errorf("%w: masterchain info: %v", ErrUnavailable, err)
	}
	acc, err := api.GetAccount(ctx, block, addr)
	if err != nil {
		return Account{}, fmt.Errorf("%w: get account: %v", ErrUnavailable, err)
	}
	if acc == nil || !acc.IsActive || acc.State == nil {
		return Account{Active: false}, nil
	}
	nano := acc.State.Balance.Nano()
	if nano == nil || !nano.IsInt64() {
		return Account{}, fmt.Errorf("%w: balance out of int64 range", ErrUnavailable)
	}
	return Account{Active: true, BalanceNanoton: nano.Int64()}, nil
}

// Balance is Account without the deployment bit.
func (c *Client) Balance(ctx context.Context, raw string) (int64, error) {
	acc, err := c.Account(ctx, raw)
	if err != nil {
		return 0, err
	}
	return acc.BalanceNanoton, nil
}

// Seqno reads the wallet contract's replay counter. It is read at the same
// masterchain block as the other queries so a caller can build one consistent
// transaction.
func (c *Client) Seqno(ctx context.Context, raw string) (uint32, error) {
	addr, err := ParseAddress(raw)
	if err != nil {
		return 0, err
	}
	api, err := c.connect(ctx)
	if err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(ctx, c.cfg.RequestTimeout)
	defer cancel()
	block, err := api.CurrentMasterchainInfo(ctx)
	if err != nil {
		return 0, fmt.Errorf("%w: masterchain info: %v", ErrUnavailable, err)
	}
	return c.seqno(ctx, api, block, addr)
}

func (c *Client) seqno(ctx context.Context, api ton.APIClientWrapped, block *ton.BlockIDExt, addr *address.Address) (uint32, error) {
	res, err := api.RunGetMethod(ctx, block, addr, "seqno")
	if err != nil {
		return 0, fmt.Errorf("%w: seqno get-method: %v", ErrUnavailable, err)
	}
	tuple := res.AsTuple()
	if len(tuple) == 0 {
		return 0, nil
	}
	n, ok := tuple[0].(*big.Int)
	if !ok || n.Sign() < 0 || !n.IsInt64() {
		return 0, fmt.Errorf("%w: malformed seqno result", ErrUnavailable)
	}
	return uint32(n.Int64()), nil
}

// SendExternal submits one signed external message. A transport success is not a
// finality proof; callers that need confirmation poll the account's seqno.
func (c *Client) SendExternal(ctx context.Context, msg *tlb.ExternalMessage) error {
	if msg == nil {
		return fmt.Errorf("%w: nil external message", ErrUnavailable)
	}
	api, err := c.connect(ctx)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, c.cfg.RequestTimeout)
	defer cancel()
	if err := api.SendExternalMessage(ctx, msg); err != nil {
		return fmt.Errorf("%w: send external: %v", ErrUnavailable, err)
	}
	return nil
}

// Probe performs one real read against the configured network and reports
// whether it is reachable. Unlike the construction-time Validate, it actually
// opens a connection, so it is the online check an operator runs after enabling
// the chain. A probe against the public pool is a live mainnet/testnet read.
func (c *Client) Probe(ctx context.Context) error {
	api, err := c.connect(ctx)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, c.cfg.RequestTimeout)
	defer cancel()
	block, err := api.CurrentMasterchainInfo(ctx)
	if err != nil {
		return fmt.Errorf("%w: masterchain info: %v", ErrUnavailable, err)
	}
	if block == nil {
		return fmt.Errorf("%w: empty masterchain info", ErrUnavailable)
	}
	return nil
}

// ParseAddress accepts either a friendly (base64 or .ton) address or a raw
// "workchain:hex" one, and rejects the none address. It is the single address
// normalisation point for the chain layer.
func ParseAddress(raw string) (*address.Address, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: empty address", ErrConfig)
	}
	var (
		addr *address.Address
		err  error
	)
	if strings.Contains(trimmed, ":") {
		addr, err = address.ParseRawAddr(trimmed)
	} else {
		addr, err = address.ParseAddr(trimmed)
	}
	if err != nil || addr == nil || addr.IsAddrNone() {
		return nil, fmt.Errorf("%w: invalid address %q", ErrConfig, raw)
	}
	return addr, nil
}

// IsUnavailable reports whether err came from this package's chain boundary.
func IsUnavailable(err error) bool {
	return errors.Is(err, ErrUnavailable)
}
