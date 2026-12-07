package ton

import (
	"context"
	"strings"
)

// GiftMarketConfigurer is implemented by chains whose marketplace contract can
// be configured after construction (the offline simulator and the real client).
type GiftMarketConfigurer interface {
	SetGiftMarketAddress(raw string)
}

// SetGiftMarketAddress overrides the marketplace contract on a live client. An
// invalid address is ignored (the marketplace stays disabled), mirroring the
// offline simulator.
func (c *Client) SetGiftMarketAddress(raw string) {
	if c == nil {
		return
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		c.cfg.GiftMarketAddress = ""
		return
	}
	addr, err := ParseAddress(trimmed)
	if err != nil {
		c.cfg.GiftMarketAddress = ""
		return
	}
	c.cfg.GiftMarketAddress = addr.String()
}

// GiftMarketAddress reports the configured marketplace contract, if any.
func (c *Client) GiftMarketAddress() string {
	if c == nil {
		return ""
	}
	return c.cfg.GiftMarketAddress
}

// SetGiftMarketABI records the message set the configured marketplace speaks.
func (c *Client) SetGiftMarketABI(v ABIVersion) {
	if c == nil {
		return
	}
	if v != ABIV2 {
		v = ABIV1
	}
	c.cfg.GiftMarketABI = v
}

// GiftMarketABI reports the configured marketplace ABI version; unset is v1.
func (c *Client) GiftMarketABI() ABIVersion {
	if c == nil || c.cfg.GiftMarketABI != ABIV2 {
		return ABIV1
	}
	return ABIV2
}

// GiftSale is unavailable on the generic client: reading a telesrv marketplace
// listing needs the deployment's own contract get-method, which the shared
// client does not know. A deployment layers its reader on top, like NFTChain.
func (c *Client) GiftSale(context.Context, string) (GiftSale, bool, error) {
	if c == nil || c.cfg.GiftMarketAddress == "" {
		return GiftSale{}, false, ErrGiftMarketDisabled
	}
	return GiftSale{}, false, ErrUnavailable
}

// GiftOffer is unavailable on the generic client (see GiftSale).
func (c *Client) GiftOffer(context.Context, int64) (GiftOffer, bool, error) {
	if c == nil || c.cfg.GiftMarketAddress == "" {
		return GiftOffer{}, false, ErrGiftMarketDisabled
	}
	return GiftOffer{}, false, ErrUnavailable
}

// GiftOffers is unavailable on the generic client (see GiftSale).
func (c *Client) GiftOffers(context.Context, string, int) ([]GiftOffer, error) {
	if c == nil || c.cfg.GiftMarketAddress == "" {
		return nil, ErrGiftMarketDisabled
	}
	return nil, ErrUnavailable
}

var (
	_ GiftMarketChain      = (*Client)(nil)
	_ GiftMarketConfigurer = (*Client)(nil)
)
