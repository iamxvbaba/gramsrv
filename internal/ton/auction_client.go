package ton

import (
	"context"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/xssnick/tonutils-go/address"
	"github.com/xssnick/tonutils-go/tvm/cell"
)

// SetAuctionAddress overrides the name-auction contract on a live client. An
// invalid address is ignored (the escrow stays disabled), mirroring the offline
// simulator.
func (c *Client) SetAuctionAddress(raw string) {
	if c == nil {
		return
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		c.cfg.AuctionAddress = ""
		return
	}
	addr, err := ParseAddress(trimmed)
	if err != nil {
		c.cfg.AuctionAddress = ""
		return
	}
	c.cfg.AuctionAddress = addr.String()
}

// AuctionAddress reports the configured name-auction contract, if any.
func (c *Client) AuctionAddress() string {
	if c == nil {
		return ""
	}
	return c.cfg.AuctionAddress
}

// AuctionV2ByHash reads the escrow auction for a name through AuctionV2GetMethod.
// It reuses gramsrv's own ABI v2 get-method, so unlike the deployment-specific
// gift-market reader it can be answered by the shared client.
func (c *Client) AuctionV2ByHash(ctx context.Context, name string) (Auction, bool, error) {
	if c == nil || c.cfg.AuctionAddress == "" {
		return Auction{}, false, nil
	}
	contract, err := ParseAddress(c.cfg.AuctionAddress)
	if err != nil {
		return Auction{}, false, ErrAuctionInputInvalid
	}
	api, err := c.connect(ctx)
	if err != nil {
		return Auction{}, false, err
	}
	callCtx, cancel := context.WithTimeout(ctx, c.cfg.RequestTimeout)
	defer cancel()
	block, err := api.CurrentMasterchainInfo(callCtx)
	if err != nil {
		return Auction{}, false, fmt.Errorf("%w: masterchain info: %v", ErrUnavailable, err)
	}
	hash := new(big.Int).SetBytes(AuctionNameHash(name))
	res, err := api.RunGetMethod(callCtx, block, contract, AuctionV2GetMethod, hash)
	if err != nil {
		return Auction{}, false, fmt.Errorf("%w: auction get-method: %v", ErrUnavailable, err)
	}
	return parseAuctionV2Tuple(res.AsTuple(), name)
}

// AuctionV2Bids needs an event index; the lite-server API has no history
// enumeration. The reconciler still projects the auction's highest bid (read via
// AuctionV2GetMethod); a deployment that wants the full bid ladder layers an
// indexer reader on top, like NFTChain.
func (c *Client) AuctionV2Bids(context.Context, string, int) ([]AuctionBid, error) {
	return nil, fmt.Errorf("%w: auction bid enumeration requires an indexer", ErrUnavailable)
}

// parseAuctionV2Tuple maps the AuctionV2GetMethod stack into an Auction. An
// empty tuple means the name has no auction; a malformed one (a contract that
// does not implement the ABI) is an error rather than a fabricated state.
func parseAuctionV2Tuple(tuple []any, name string) (Auction, bool, error) {
	if len(tuple) == 0 {
		return Auction{}, false, nil
	}
	if len(tuple) < 6 {
		return Auction{}, false, fmt.Errorf("%w: auction get-method returned %d values, want 6", ErrUnavailable, len(tuple))
	}
	intAt := func(i int) (int64, error) {
		n, ok := tuple[i].(*big.Int)
		if !ok || n == nil || !n.IsInt64() {
			return 0, fmt.Errorf("%w: auction get-method value %d is not an integer", ErrUnavailable, i)
		}
		return n.Int64(), nil
	}
	minBid, err := intAt(0)
	if err != nil {
		return Auction{}, false, err
	}
	endsAt, err := intAt(1)
	if err != nil {
		return Auction{}, false, err
	}
	owner, err := tupleAddressValue(tuple[2])
	if err != nil {
		return Auction{}, false, err
	}
	highest, err := intAt(3)
	if err != nil {
		return Auction{}, false, err
	}
	bidder, err := tupleAddressValue(tuple[4])
	if err != nil {
		return Auction{}, false, err
	}
	settled, err := intAt(5)
	if err != nil {
		return Auction{}, false, err
	}
	auction := Auction{
		Name:       name,
		MinBid:     minBid,
		HighestBid: highest,
		EndTime:    time.Unix(endsAt, 0).UTC(),
		Settled:    settled != 0,
	}
	if owner != nil && !owner.IsAddrNone() {
		auction.Owner = owner.String()
	}
	if bidder != nil && !bidder.IsAddrNone() {
		auction.HighestBidder = bidder.String()
	}
	return auction, true, nil
}

// tupleAddressValue reads an address out of a get-method stack element, which
// tonutils returns as a *cell.Slice (a serialized address) or, already decoded,
// as an *address.Address. A nil element is no address.
func tupleAddressValue(v any) (*address.Address, error) {
	switch t := v.(type) {
	case nil:
		return nil, nil
	case *address.Address:
		return t, nil
	case *cell.Slice:
		addr, err := t.LoadAddr()
		if err != nil {
			return nil, fmt.Errorf("%w: auction get-method address: %v", ErrUnavailable, err)
		}
		return addr, nil
	case *cell.Cell:
		slice, err := t.BeginParse()
		if err != nil {
			return nil, fmt.Errorf("%w: auction get-method address: %v", ErrUnavailable, err)
		}
		addr, err := slice.LoadAddr()
		if err != nil {
			return nil, fmt.Errorf("%w: auction get-method address: %v", ErrUnavailable, err)
		}
		return addr, nil
	default:
		return nil, fmt.Errorf("%w: auction get-method value is not an address", ErrUnavailable)
	}
}

var (
	_ AuctionV2Backend    = (*Client)(nil)
	_ AuctionV2Configurer = (*Client)(nil)
)
