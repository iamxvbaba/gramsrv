package nameauction

import (
	"context"
	"errors"
	"fmt"

	"github.com/xssnick/tonutils-go/tvm/cell"

	"telesrv/internal/domain"
	"telesrv/internal/ton"
)

// ErrWinnerUnbound reports that a settled auction's winning address is not bound
// to any account, so the name cannot be handed to a registry holder.
var ErrWinnerUnbound = errors.New("name auction winner address is not bound to an account")

// ErrRegistryUnavailable reports that the ownership registry a settlement would
// write to is not wired in.
var ErrRegistryUnavailable = errors.New("name auction registry is unavailable")

// BodySender submits an internal message body from the server custody wallet
// that owns the auction contract. It is the write seam onto the chain; the
// custodial wallet and signing live in the wallet layer.
type BodySender interface {
	SendAuctionBody(ctx context.Context, toAddress string, amountNanoton int64, body *cell.Cell) error
}

// EscrowChain is the read side of the configured auction contract.
type EscrowChain interface {
	AuctionAddress() string
	AuctionV2ByHash(ctx context.Context, name string) (ton.Auction, bool, error)
	AuctionV2Bids(ctx context.Context, name string, limit int) ([]ton.AuctionBid, error)
}

// Escrow drives telesrv's name-auction escrow contract (docs/ton-abi-v2.md). It
// is optional: with no contract configured the auction stays server-side
// bookkeeping, exactly as before. ownerAddress is the custody wallet that owns
// the contract; the contract requires the AuctionOpen sender and its named owner
// to be that address.
type Escrow struct {
	chain            EscrowChain
	sender           BodySender
	ownerAddress     string
	openValueNanoton int64
}

// NewEscrow wires the escrow. A nil chain, sender or empty owner address yields
// an unconfigured escrow (Configured reports false).
func NewEscrow(chain EscrowChain, sender BodySender, ownerAddress string, openValueNanoton int64) *Escrow {
	if openValueNanoton < 0 {
		openValueNanoton = 0
	}
	return &Escrow{chain: chain, sender: sender, ownerAddress: ownerAddress, openValueNanoton: openValueNanoton}
}

// Configured reports whether the escrow can write to a live contract.
func (e *Escrow) Configured() bool {
	return e != nil && e.chain != nil && e.sender != nil && e.chain.AuctionAddress() != "" && e.ownerAddress != ""
}

// Open submits the AuctionOpen body for an auction. It fails closed when the
// escrow is unconfigured, but a successful send is not contract finality: the
// custody path submits the external message without observing the contract's
// exit code, so the reconciler's get-method read is the convergence signal.
func (e *Escrow) Open(ctx context.Context, a domain.NameAuction) error {
	if !e.Configured() {
		return ton.ErrAuctionInputInvalid
	}
	owner, err := ton.ParseAddress(e.ownerAddress)
	if err != nil {
		return ton.ErrAuctionInputInvalid
	}
	body, err := ton.BuildAuctionOpenBody(uint64(a.ID), ton.AuctionNameHash(a.Name), a.MinBidNanoton, uint32(a.EndsAt.Unix()), owner)
	if err != nil {
		return err
	}
	return e.sender.SendAuctionBody(ctx, e.chain.AuctionAddress(), e.openValueNanoton, body)
}

// Settle submits the AuctionSettle body for an ended auction. Like Open it only
// submits; the reconciler confirms the outcome by reading the contract, and a
// contract rejection is not reported back to this call.
func (e *Escrow) Settle(ctx context.Context, a domain.NameAuction) error {
	if !e.Configured() {
		return ton.ErrAuctionInputInvalid
	}
	body, err := ton.BuildAuctionSettleBody(uint64(a.ID), ton.AuctionNameHash(a.Name))
	if err != nil {
		return err
	}
	return e.sender.SendAuctionBody(ctx, e.chain.AuctionAddress(), 0, body)
}

// Read returns the on-chain escrow auction for a name, found=false when the
// escrow is unconfigured or the name has no auction on chain.
func (e *Escrow) Read(ctx context.Context, name string) (ton.Auction, bool, error) {
	if !e.Configured() {
		return ton.Auction{}, false, nil
	}
	return e.chain.AuctionV2ByHash(ctx, name)
}

// ReadBids returns an auction's on-chain bids, newest first. A backend without
// an index reports ton.ErrUnavailable, which the reconciler treats as "fall back
// to the highest-bid projection".
func (e *Escrow) ReadBids(ctx context.Context, name string, limit int) ([]ton.AuctionBid, error) {
	if !e.Configured() {
		return nil, ton.ErrUnavailable
	}
	return e.chain.AuctionV2Bids(ctx, name, limit)
}

// RegistryAssigner hands a settled name to its winner through the ownership
// registry (collectible usernames or +888 numbers). The winner is an on-chain
// address; it is resolved to the account bound to that wallet first.
type RegistryAssigner struct {
	resolve   func(ctx context.Context, address string) (int64, bool, error)
	usernames UsernameRegistry
	phones    PhoneRegistry
	actor     string
}

// UsernameRegistry is the slice of the username registry a settlement writes to.
type UsernameRegistry interface {
	Transfer(ctx context.Context, req domain.TransferCollectibleUsernameRequest) (domain.CollectibleUsername, bool, error)
}

// PhoneRegistry is the slice of the +888 registry a settlement writes to.
type PhoneRegistry interface {
	TransferCollectiblePhone(ctx context.Context, req domain.TransferCollectiblePhoneRequest) (domain.CollectiblePhone, bool, error)
}

// NewRegistryAssigner wires the settlement assigner. resolve maps a verified TON
// address back to its account (wallet.Service.UserByAddress).
func NewRegistryAssigner(resolve func(ctx context.Context, address string) (int64, bool, error), usernames UsernameRegistry, phones PhoneRegistry, actor string) *RegistryAssigner {
	return &RegistryAssigner{resolve: resolve, usernames: usernames, phones: phones, actor: actor}
}

// AssignName resolves the winner and moves the asset. The command key is derived
// from the auction id, so a retried settlement is a no-op in the registry.
func (r *RegistryAssigner) AssignName(ctx context.Context, auction domain.NameAuction) error {
	if r == nil || r.resolve == nil || auction.HighestBidder == "" {
		return nil
	}
	userID, found, err := r.resolve(ctx, auction.HighestBidder)
	if err != nil {
		return err
	}
	if !found || userID <= 0 {
		return ErrWinnerUnbound
	}
	commandKey := fmt.Sprintf("nameauction:%d", auction.ID)
	switch auction.Kind {
	case domain.NameAuctionKindUsername:
		if r.usernames == nil {
			return ErrRegistryUnavailable
		}
		_, _, err := r.usernames.Transfer(ctx, domain.TransferCollectibleUsernameRequest{
			Username:   auction.Name,
			To:         domain.Peer{Type: domain.PeerTypeUser, ID: userID},
			Actor:      r.actor,
			Reason:     "name auction settlement",
			CommandKey: commandKey,
		})
		return err
	case domain.NameAuctionKindPhone:
		if r.phones == nil {
			return ErrRegistryUnavailable
		}
		_, _, err := r.phones.TransferCollectiblePhone(ctx, domain.TransferCollectiblePhoneRequest{
			Phone:      auction.Name,
			ToUserID:   userID,
			Actor:      r.actor,
			Reason:     "name auction settlement",
			CommandKey: commandKey,
		})
		return err
	default:
		return domain.ErrNameAuctionInvalid
	}
}

var _ Assigner = (*RegistryAssigner)(nil)
