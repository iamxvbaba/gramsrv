package wallet

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/xssnick/tonutils-go/address"
	"github.com/xssnick/tonutils-go/tlb"
	"github.com/xssnick/tonutils-go/tvm/cell"

	"telesrv/internal/domain"
	"telesrv/internal/ton"
)

var (
	// ErrChainDisabled reports that no real TON chain is wired in.
	ErrChainDisabled = errors.New("ton chain is not configured")
	// ErrChainKeyMissing reports a wallet that cannot sign on-chain: it was
	// imported, so telesrv never held its private key.
	ErrChainKeyMissing = errors.New("wallet has no server-held key")
	// ErrChainInvalidRequest reports a malformed transfer request.
	ErrChainInvalidRequest = errors.New("invalid chain transfer request")
	// ErrChainInsufficient reports that the on-chain balance cannot cover the
	// transfer plus the attached forward value.
	ErrChainInsufficient = errors.New("insufficient on-chain balance")
)

// ChainTransferRequest is one custodial on-chain transfer. The sender's key
// never leaves the process; the recipient is addressed by its TON address.
type ChainTransferRequest struct {
	FromUserID    int64
	ToAddress     string
	AmountNanoton int64
	Comment       string
	// RandomID is the caller's idempotency key; it is not sent on-chain (the
	// wallet sequence number already makes a signed message single-use) but is
	// returned so the caller can correlate the result.
	RandomID int64
	// Gas optionally overrides the deployment policy for this one transfer.
	Gas ton.GasOverride
}

// ChainTransferResult describes a submitted transfer. A transport success is not
// finality; a caller that needs confirmation waits for the sequence number to
// advance.
type ChainTransferResult struct {
	Network           ton.Network
	SenderAddress     string
	Seqno             uint32
	TotalDebitNanoton int64
}

// DefaultNFTTransferNanoton is the value attached to an NFT transfer message
// when the caller does not set one. It covers the item contract's processing and
// the forward to the new owner.
const DefaultNFTTransferNanoton = 50_000_000

// NFTTransferRequest moves one on-chain NFT from a server-custodied wallet to a
// new owner. The item is addressed directly so the same path serves gifts,
// usernames and +888 numbers.
type NFTTransferRequest struct {
	FromUserID int64
	// ItemAddress is the NFT item's own contract address.
	ItemAddress string
	// ToAddress is the new owner's wallet address.
	ToAddress string
	// ResponseAddress receives the transfer response; defaults to the sender.
	ResponseAddress string
	// ForwardNanoton is the value attached to the internal message. Zero uses
	// DefaultNFTTransferNanoton.
	ForwardNanoton int64
	Gas            ton.GasOverride
}

// ChainBodyTransferRequest sends an arbitrary internal message body from a
// server-custodied wallet. It is how the name-auction escrow submits its
// AuctionOpen/AuctionSettle bodies to the configured contract, where the
// attached value is the escrow deposit attached to the contract call.
type ChainBodyTransferRequest struct {
	FromUserID int64
	ToAddress  string
	// AmountNanoton is the value attached to the internal message. It is the
	// escrow deposit for an open body and may be zero for a settle body.
	AmountNanoton int64
	// Body is the internal message body. It must be non-nil.
	Body *cell.Cell
	// Bounce requests a bounced message if the destination rejects the body.
	Bounce bool
	Gas    ton.GasOverride
}

// ChainKeyStore is the narrow slice of wallet storage the chain service needs:
// the sealed custody key of a server-generated wallet.
type ChainKeyStore interface {
	WalletKey(ctx context.Context, userID int64) (*StoredWalletKey, bool, error)
}

// ChainService signs and submits custodial transfers on the real TON network.
// It is deliberately separate from Service: the ledger path stays untouched and
// an operator can run the chain read-only until transfers are enabled.
type ChainService struct {
	chain   ton.Chain
	keys    *KeyCipher
	store   ChainKeyStore
	gas     ton.GasPolicy
	testnet bool
	now     func() time.Time
}

// NewChainService wires a chain client with the wallet master key and custody
// store. network selects the address flavour (testnet addresses differ).
func NewChainService(chain ton.Chain, keys *KeyCipher, store ChainKeyStore, gas ton.GasPolicy, network ton.Network) (*ChainService, error) {
	if chain == nil || keys == nil || store == nil {
		return nil, ErrChainDisabled
	}
	if err := gas.Validate(); err != nil {
		return nil, err
	}
	return &ChainService{chain: chain, keys: keys, store: store, gas: gas, testnet: network == ton.NetworkTestnet, now: time.Now}, nil
}

// Account reads the on-chain account for an address (used by the transaction
// stream's balance watcher).
func (s *ChainService) Account(ctx context.Context, address string) (ton.Account, error) {
	if s == nil || s.chain == nil {
		return ton.Account{}, ErrChainDisabled
	}
	return s.chain.Account(ctx, address)
}

// CustodyAddress reports the on-chain address of the custodial wallet that signs
// for userID. The name-auction escrow compares it with the auction contract's
// configured owner, so the open body names the address that will actually send
// it. It fails closed for an imported (keyless) wallet.
func (s *ChainService) CustodyAddress(ctx context.Context, userID int64) (string, bool, error) {
	if s == nil || s.keys == nil || s.store == nil {
		return "", false, ErrChainDisabled
	}
	if userID <= 0 {
		return "", false, ErrChainInvalidRequest
	}
	record, found, err := s.store.WalletKey(ctx, userID)
	if err != nil {
		return "", false, err
	}
	if !found || record == nil {
		return "", false, nil
	}
	ciphertext, err := base64.RawStdEncoding.DecodeString(record.Ciphertext)
	if err != nil {
		return "", false, ErrChainKeyMissing
	}
	nonce, err := base64.RawStdEncoding.DecodeString(record.Nonce)
	if err != nil {
		return "", false, ErrChainKeyMissing
	}
	private, err := s.keys.Open(ciphertext, nonce)
	if err != nil {
		return "", false, ErrWalletKeyFile
	}
	defer clear(private)
	if len(private) != ed25519.PrivateKeySize {
		return "", false, ErrChainKeyMissing
	}
	public := ed25519.PrivateKey(private).Public().(ed25519.PublicKey)
	_, sender, err := EngineAccount(public, s.testnet)
	if err != nil {
		return "", false, err
	}
	return sender.String(), true, nil
}

// Gas returns the deployment policy, so a caller can render the fee ceiling
// without re-reading configuration.
func (s *ChainService) Gas() ton.GasPolicy {
	if s == nil {
		return ton.GasPolicy{}
	}
	return s.gas
}

// Transfer builds, signs and submits one on-chain transfer. It fails closed:
// without a chain, a key, or enough balance it refuses rather than reporting a
// fictional success.
func (s *ChainService) Transfer(ctx context.Context, req ChainTransferRequest) (ChainTransferResult, error) {
	if s == nil || s.chain == nil || s.keys == nil || s.store == nil {
		return ChainTransferResult{}, ErrChainDisabled
	}
	if req.FromUserID <= 0 || req.AmountNanoton <= 0 || req.AmountNanoton > math.MaxInt64-s.gas.ForwardNanoton {
		return ChainTransferResult{}, ErrChainInvalidRequest
	}
	dst, err := ton.ParseAddress(req.ToAddress)
	if err != nil {
		return ChainTransferResult{}, ErrChainInvalidRequest
	}
	gas, err := s.gas.Apply(req.Gas)
	if err != nil {
		return ChainTransferResult{}, ErrChainInvalidRequest
	}

	record, found, err := s.store.WalletKey(ctx, req.FromUserID)
	if err != nil {
		return ChainTransferResult{}, err
	}
	if !found || record == nil {
		return ChainTransferResult{}, ErrChainKeyMissing
	}
	ciphertext, err := base64.RawStdEncoding.DecodeString(record.Ciphertext)
	if err != nil {
		return ChainTransferResult{}, ErrChainKeyMissing
	}
	nonce, err := base64.RawStdEncoding.DecodeString(record.Nonce)
	if err != nil {
		return ChainTransferResult{}, ErrChainKeyMissing
	}
	private, err := s.keys.Open(ciphertext, nonce)
	if err != nil {
		return ChainTransferResult{}, ErrWalletKeyFile
	}
	defer clear(private)
	if len(private) != ed25519.PrivateKeySize {
		return ChainTransferResult{}, ErrChainKeyMissing
	}
	public := ed25519.PrivateKey(private).Public().(ed25519.PublicKey)
	stateInit, sender, err := EngineAccount(public, s.testnet)
	if err != nil {
		return ChainTransferResult{}, err
	}

	account, err := s.chain.Account(ctx, sender.String())
	if err != nil {
		return ChainTransferResult{}, err
	}
	// totalDebit is what leaves the sender: the transferred amount plus any
	// attached forward value (delivered with the transfer, not a separate fee).
	totalDebit := req.AmountNanoton + gas.ForwardNanoton
	// Send mode 3 pays the network fee from the same balance. Reserve the policy's
	// fee ceiling so the account can always cover it; the real fee is set by
	// validators and is normally far below the ceiling.
	required := totalDebit
	if gas.MaxFeeNanoton > 0 {
		if totalDebit > math.MaxInt64-gas.MaxFeeNanoton {
			return ChainTransferResult{}, ErrChainInsufficient
		}
		required += gas.MaxFeeNanoton
	}
	if account.BalanceNanoton < required {
		return ChainTransferResult{}, ErrChainInsufficient
	}

	var seqno uint32
	if account.Active {
		seqno, err = s.chain.Seqno(ctx, sender.String())
		if err != nil {
			return ChainTransferResult{}, err
		}
	}

	expiry := uint32(s.now().Add(gas.Expiry).Unix())
	body, err := ton.BuildWalletEngineTransferBody(dst, totalDebit, sanitizeTransferComment(req.Comment), seqno, expiry, gas.SendMode, gas.Bounce, s.testnet)
	if err != nil {
		return ChainTransferResult{}, err
	}
	signature := ed25519.Sign(ed25519.PrivateKey(private), body.Hash())
	signed := cell.BeginCell().MustStoreSlice(signature, 512).MustStoreRef(body).EndCell()
	ext := &tlb.ExternalMessage{DstAddr: sender, Body: signed}
	// A wallet that has never sent is not deployed yet; its first external
	// message must carry the StateInit that creates it.
	if !account.Active {
		ext.StateInit = stateInit
	}
	if err := s.chain.SendExternal(ctx, ext); err != nil {
		return ChainTransferResult{}, err
	}
	return ChainTransferResult{
		Network:           s.chain.Network(),
		SenderAddress:     sender.String(),
		Seqno:             seqno,
		TotalDebitNanoton: totalDebit,
	}, nil
}

// TransferNFT builds, signs and submits an NFT transfer from the sender's
// custodial wallet to a new owner's address. It fails closed like Transfer.
func (s *ChainService) TransferNFT(ctx context.Context, req NFTTransferRequest) (ChainTransferResult, error) {
	if s == nil || s.chain == nil || s.keys == nil || s.store == nil {
		return ChainTransferResult{}, ErrChainDisabled
	}
	if req.FromUserID <= 0 || req.ItemAddress == "" || req.ToAddress == "" {
		return ChainTransferResult{}, ErrChainInvalidRequest
	}
	itemAddr, err := ton.ParseAddress(req.ItemAddress)
	if err != nil {
		return ChainTransferResult{}, ErrChainInvalidRequest
	}
	newOwner, err := ton.ParseAddress(req.ToAddress)
	if err != nil {
		return ChainTransferResult{}, ErrChainInvalidRequest
	}
	var responseDest *address.Address
	if req.ResponseAddress != "" {
		if responseDest, err = ton.ParseAddress(req.ResponseAddress); err != nil {
			return ChainTransferResult{}, ErrChainInvalidRequest
		}
	}
	gas, err := s.gas.Apply(req.Gas)
	if err != nil {
		return ChainTransferResult{}, ErrChainInvalidRequest
	}

	record, found, err := s.store.WalletKey(ctx, req.FromUserID)
	if err != nil {
		return ChainTransferResult{}, err
	}
	if !found || record == nil {
		return ChainTransferResult{}, ErrChainKeyMissing
	}
	ciphertext, err := base64.RawStdEncoding.DecodeString(record.Ciphertext)
	if err != nil {
		return ChainTransferResult{}, ErrChainKeyMissing
	}
	nonce, err := base64.RawStdEncoding.DecodeString(record.Nonce)
	if err != nil {
		return ChainTransferResult{}, ErrChainKeyMissing
	}
	private, err := s.keys.Open(ciphertext, nonce)
	if err != nil {
		return ChainTransferResult{}, ErrWalletKeyFile
	}
	defer clear(private)
	if len(private) != ed25519.PrivateKeySize {
		return ChainTransferResult{}, ErrChainKeyMissing
	}
	public := ed25519.PrivateKey(private).Public().(ed25519.PublicKey)
	stateInit, sender, err := EngineAccount(public, s.testnet)
	if err != nil {
		return ChainTransferResult{}, err
	}
	account, err := s.chain.Account(ctx, sender.String())
	if err != nil {
		return ChainTransferResult{}, err
	}
	forward := req.ForwardNanoton
	if forward <= 0 {
		forward = DefaultNFTTransferNanoton
	}
	if account.BalanceNanoton < forward {
		return ChainTransferResult{}, ErrChainInsufficient
	}
	var seqno uint32
	if account.Active {
		if seqno, err = s.chain.Seqno(ctx, sender.String()); err != nil {
			return ChainTransferResult{}, err
		}
	}
	nftBody, err := ton.BuildNFTTransferBody(uint64(s.now().UnixNano()), newOwner, responseDest, 0)
	if err != nil {
		return ChainTransferResult{}, err
	}
	expiry := uint32(s.now().Add(gas.Expiry).Unix())
	body, err := ton.BuildWalletEngineTransferBodyWithBody(itemAddr, forward, nftBody, seqno, expiry, gas.SendMode, true, s.testnet)
	if err != nil {
		return ChainTransferResult{}, err
	}
	signature := ed25519.Sign(ed25519.PrivateKey(private), body.Hash())
	signed := cell.BeginCell().MustStoreSlice(signature, 512).MustStoreRef(body).EndCell()
	ext := &tlb.ExternalMessage{DstAddr: sender, Body: signed}
	if !account.Active {
		ext.StateInit = stateInit
	}
	if err := s.chain.SendExternal(ctx, ext); err != nil {
		return ChainTransferResult{}, err
	}
	return ChainTransferResult{Network: s.chain.Network(), SenderAddress: sender.String(), Seqno: seqno, TotalDebitNanoton: forward}, nil
}

// TransferBody builds, signs and submits one internal message carrying an
// arbitrary body from the sender's custodial wallet. The name-auction escrow
// uses it to call its contract (open/settle); it fails closed like Transfer.
func (s *ChainService) TransferBody(ctx context.Context, req ChainBodyTransferRequest) (ChainTransferResult, error) {
	if s == nil || s.chain == nil || s.keys == nil || s.store == nil {
		return ChainTransferResult{}, ErrChainDisabled
	}
	if req.FromUserID <= 0 || req.ToAddress == "" || req.Body == nil || req.AmountNanoton < 0 {
		return ChainTransferResult{}, ErrChainInvalidRequest
	}
	dst, err := ton.ParseAddress(req.ToAddress)
	if err != nil {
		return ChainTransferResult{}, ErrChainInvalidRequest
	}
	gas, err := s.gas.Apply(req.Gas)
	if err != nil {
		return ChainTransferResult{}, ErrChainInvalidRequest
	}

	record, found, err := s.store.WalletKey(ctx, req.FromUserID)
	if err != nil {
		return ChainTransferResult{}, err
	}
	if !found || record == nil {
		return ChainTransferResult{}, ErrChainKeyMissing
	}
	ciphertext, err := base64.RawStdEncoding.DecodeString(record.Ciphertext)
	if err != nil {
		return ChainTransferResult{}, ErrChainKeyMissing
	}
	nonce, err := base64.RawStdEncoding.DecodeString(record.Nonce)
	if err != nil {
		return ChainTransferResult{}, ErrChainKeyMissing
	}
	private, err := s.keys.Open(ciphertext, nonce)
	if err != nil {
		return ChainTransferResult{}, ErrWalletKeyFile
	}
	defer clear(private)
	if len(private) != ed25519.PrivateKeySize {
		return ChainTransferResult{}, ErrChainKeyMissing
	}
	public := ed25519.PrivateKey(private).Public().(ed25519.PublicKey)
	stateInit, sender, err := EngineAccount(public, s.testnet)
	if err != nil {
		return ChainTransferResult{}, err
	}
	account, err := s.chain.Account(ctx, sender.String())
	if err != nil {
		return ChainTransferResult{}, err
	}
	required := req.AmountNanoton
	if gas.MaxFeeNanoton > 0 {
		if required > math.MaxInt64-gas.MaxFeeNanoton {
			return ChainTransferResult{}, ErrChainInsufficient
		}
		required += gas.MaxFeeNanoton
	}
	if account.BalanceNanoton < required {
		return ChainTransferResult{}, ErrChainInsufficient
	}
	var seqno uint32
	if account.Active {
		if seqno, err = s.chain.Seqno(ctx, sender.String()); err != nil {
			return ChainTransferResult{}, err
		}
	}
	expiry := uint32(s.now().Add(gas.Expiry).Unix())
	body, err := ton.BuildWalletEngineTransferBodyWithBody(dst, req.AmountNanoton, req.Body, seqno, expiry, gas.SendMode, req.Bounce, s.testnet)
	if err != nil {
		return ChainTransferResult{}, err
	}
	signature := ed25519.Sign(ed25519.PrivateKey(private), body.Hash())
	signed := cell.BeginCell().MustStoreSlice(signature, 512).MustStoreRef(body).EndCell()
	ext := &tlb.ExternalMessage{DstAddr: sender, Body: signed}
	if !account.Active {
		ext.StateInit = stateInit
	}
	if err := s.chain.SendExternal(ctx, ext); err != nil {
		return ChainTransferResult{}, err
	}
	return ChainTransferResult{Network: s.chain.Network(), SenderAddress: sender.String(), Seqno: seqno, TotalDebitNanoton: req.AmountNanoton}, nil
}

// chainBalanceSource answers a wallet's balance from the real chain instead of
// the local ledger. It resolves the account's address through the same link
// store the wallet itself uses.
type chainBalanceSource struct {
	chain ton.Chain
	links func(ctx context.Context, ids []int64) ([]domain.WalletLink, error)
}

// TONChainBalanceSource binds wallet balances to the real TON network. A nil
// chain or link lookup yields a source that always reports the chain as
// unavailable, so a misconfigured deployment fails closed.
func TONChainBalanceSource(chain ton.Chain, links func(ctx context.Context, ids []int64) ([]domain.WalletLink, error)) BalanceSource {
	return chainBalanceSource{chain: chain, links: links}
}

func (s chainBalanceSource) AccountBalance(ctx context.Context, userID int64) (int64, error) {
	if s.chain == nil || s.links == nil {
		return 0, ErrProviderUnavailable
	}
	links, err := s.links(ctx, []int64{userID})
	if err != nil {
		return 0, err
	}
	if len(links) == 0 {
		// No wallet yet is zero money, not an error: Create calls this before
		// the binding is committed.
		return 0, nil
	}
	account, err := s.chain.Account(ctx, links[0].Address)
	if err != nil {
		return 0, err
	}
	return account.BalanceNanoton, nil
}

// String makes a chain transfer result loggable without leaking key material.
func (r ChainTransferResult) String() string {
	return fmt.Sprintf("chain transfer seqno=%d debit=%d address=%s network=%s", r.Seqno, r.TotalDebitNanoton, r.SenderAddress, r.Network)
}
