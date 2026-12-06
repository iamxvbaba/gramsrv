package ton

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"
)

// Network selects which TON chain a Client talks to. TON uses a distinct
// network id (and therefore distinct account addresses) for testnet, so this is
// not merely a different endpoint list.
type Network string

const (
	NetworkMainnet Network = "mainnet"
	NetworkTestnet Network = "testnet"
)

// Official lite-server configuration URLs. An operator normally leaves
// ConfigURL empty and gets the one matching Network; self-hosting replaces or
// augments these with explicit Liteservers.
const (
	MainnetConfigURL = "https://ton-blockchain.github.io/global.config.json"
	TestnetConfigURL = "https://ton-blockchain.github.io/testnet-global.config.json"
)

// Default timeouts. ConnectTimeout bounds the initial lite-server handshake and
// RequestTimeout bounds a single chain query.
const (
	DefaultConnectTimeout = 15 * time.Second
	DefaultRequestTimeout = 30 * time.Second
)

var (
	// ErrConfig reports a TON network configuration that cannot be used. It is a
	// startup error: the server should refuse to run rather than silently fall
	// back to a fictional ledger when the operator asked for a real chain.
	ErrConfig = errors.New("invalid ton network configuration")
	// ErrUnavailable reports that a chain query could not be completed. It is the
	// single sentinel callers map to an unavailable capability.
	ErrUnavailable = errors.New("ton network unavailable")
)

// Endpoint is one self-hosted lite server: its ADNL address and the base64
// public key it presents. Both are what an operator copies out of a lite-server
// config's liteservers[] entry.
type Endpoint struct {
	// Address is host:port, e.g. 127.0.0.1:4443 or [::1]:4443.
	Address string
	// PublicKey is the base64 (standard) lite-server public key.
	PublicKey string
}

// ParseEndpoint accepts the "host:port=base64key" form used by the
// TELESRV_TON_LITESERVERS setting. The key separator is the first '='; hosts
// with an IPv6 literal must be bracketed.
func ParseEndpoint(raw string) (Endpoint, error) {
	trimmed := strings.TrimSpace(raw)
	hostPort, key, ok := strings.Cut(trimmed, "=")
	if !ok {
		return Endpoint{}, fmt.Errorf("%w: lite server entry %q is missing the =publickey suffix", ErrConfig, raw)
	}
	hostPort = strings.TrimSpace(hostPort)
	key = strings.TrimSpace(key)
	if _, _, err := net.SplitHostPort(hostPort); err != nil {
		return Endpoint{}, fmt.Errorf("%w: lite server address %q: %v", ErrConfig, hostPort, err)
	}
	if key == "" {
		return Endpoint{}, fmt.Errorf("%w: lite server %q has an empty public key", ErrConfig, hostPort)
	}
	return Endpoint{Address: hostPort, PublicKey: key}, nil
}

// Config describes how to reach the chain and how much gas telesrv is willing
// to spend on a transfer. It is validated once at startup.
type Config struct {
	// Network is mainnet or testnet.
	Network Network
	// UsePublicPool includes the official lite-server pool resolved from
	// ConfigURL. Operators that require their own node set this false and list
	// Liteservers instead.
	UsePublicPool bool
	// ConfigURL overrides the official pool config URL. Empty means "the one
	// matching Network".
	ConfigURL string
	// Liteservers are self-hosted lite servers. They are contacted alongside the
	// public pool when UsePublicPool is true, and alone when it is false.
	Liteservers []Endpoint
	// ConnectTimeout bounds the initial handshake with the pool.
	ConnectTimeout time.Duration
	// RequestTimeout bounds one query or one submit.
	RequestTimeout time.Duration
	// MaxRetries / RetryTimeout configure the lite-client retry wrapper.
	MaxRetries   int
	RetryTimeout time.Duration
	// Gas is the default policy every transfer inherits unless overridden.
	Gas GasPolicy
	// GiftMarketAddress is telesrv's collectible-gift marketplace contract
	// (Layer 234 payments.*StarGiftOnchain*). Empty disables the on-chain gift
	// marketplace: the methods fail closed with STARGIFT_ONCHAIN_UNAVAILABLE.
	GiftMarketAddress string
	// GiftMarketABI is the message set GiftMarketAddress speaks. The zero value
	// (unset) is treated as ABIV1 so an existing deployment is unchanged.
	GiftMarketABI ABIVersion
	// StakingPoolAddress is telesrv's staking-pool contract (Layer 236
	// wallet.getStakingInfo / wallet.stake / wallet.unstake). Empty disables the
	// staking family: the methods fail closed with STAKING_UNAVAILABLE.
	StakingPoolAddress string
	// AuctionAddress is telesrv's name-auction escrow contract (collectible
	// usernames and +888 numbers). Empty keeps name auctions as server-side
	// bookkeeping with no on-chain escrow.
	AuctionAddress string
	// AuctionABI is the message set AuctionAddress speaks. The zero value
	// (unset) is treated as ABIV2: the auction escrow ABI only exists as v2.
	AuctionABI ABIVersion
	// AuctionOpenValueNanoton is the value attached to an AuctionOpen call so the
	// contract can process it and hold the auction. Negative is invalid.
	AuctionOpenValueNanoton int64
}

// DefaultConfig returns the safe default: mainnet via the official pool, no
// self-hosting, and the standard gas policy. It is not enabled by itself; the
// caller decides whether a deployment uses it.
func DefaultConfig() Config {
	return Config{
		Network:        NetworkMainnet,
		UsePublicPool:  true,
		ConnectTimeout: DefaultConnectTimeout,
		RequestTimeout: DefaultRequestTimeout,
		MaxRetries:     2,
		RetryTimeout:   4 * time.Second,
		Gas:            DefaultGasPolicy(),
	}
}

// Validate rejects a configuration a Client cannot honour. A deployment that
// wanted only self-hosted lite servers and supplied none is a hard error rather
// than a silent switch to the public pool.
func (c Config) Validate() error {
	switch c.Network {
	case NetworkMainnet, NetworkTestnet:
	default:
		return fmt.Errorf("%w: unknown network %q", ErrConfig, c.Network)
	}
	if !c.UsePublicPool && len(c.Liteservers) == 0 {
		return fmt.Errorf("%w: no public pool and no self-hosted lite servers", ErrConfig)
	}
	if c.UsePublicPool && strings.TrimSpace(c.ConfigURL) != "" {
		u, err := url.Parse(c.ConfigURL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return fmt.Errorf("%w: config URL %q must be an http(s) URL", ErrConfig, c.ConfigURL)
		}
	}
	if c.ConnectTimeout <= 0 || c.RequestTimeout <= 0 {
		return fmt.Errorf("%w: timeouts must be positive", ErrConfig)
	}
	if c.MaxRetries < 0 || c.RetryTimeout < 0 {
		return fmt.Errorf("%w: retry settings must not be negative", ErrConfig)
	}
	for _, ep := range c.Liteservers {
		if _, _, err := net.SplitHostPort(ep.Address); err != nil {
			return fmt.Errorf("%w: lite server address %q: %v", ErrConfig, ep.Address, err)
		}
		if strings.TrimSpace(ep.PublicKey) == "" {
			return fmt.Errorf("%w: lite server %q has an empty public key", ErrConfig, ep.Address)
		}
	}
	if addr := strings.TrimSpace(c.GiftMarketAddress); addr != "" {
		if _, err := ParseAddress(addr); err != nil {
			return fmt.Errorf("%w: gift market address %q: %v", ErrConfig, addr, err)
		}
	}
	if addr := strings.TrimSpace(c.StakingPoolAddress); addr != "" {
		if _, err := ParseAddress(addr); err != nil {
			return fmt.Errorf("%w: staking pool address %q: %v", ErrConfig, addr, err)
		}
	}
	if addr := strings.TrimSpace(c.AuctionAddress); addr != "" {
		if _, err := ParseAddress(addr); err != nil {
			return fmt.Errorf("%w: auction address %q: %v", ErrConfig, addr, err)
		}
	}
	if c.AuctionOpenValueNanoton < 0 {
		return fmt.Errorf("%w: auction open value must not be negative", ErrConfig)
	}
	return c.Gas.Validate()
}

// ResolvedConfigURL is ConfigURL, or the official URL for Network when unset.
// It never returns empty for a valid Network.
func (c Config) ResolvedConfigURL() string {
	if strings.TrimSpace(c.ConfigURL) != "" {
		return c.ConfigURL
	}
	if c.Network == NetworkTestnet {
		return TestnetConfigURL
	}
	return MainnetConfigURL
}
