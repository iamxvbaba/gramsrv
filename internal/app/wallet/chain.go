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

// engineTransferOp is the wallet-engine transfer opcode. It is the first field
// of the wallet body a signed external message carries; the wallet address, the
// expiry, the sequence number and the send mode follow it.
const engineTransferOp uint32 = 0x63896e75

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
	totalDebit := req.AmountNanoton + gas.ForwardNanoton
	if account.BalanceNanoton < totalDebit {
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
	body, err := engineTransferBody(dst, totalDebit, req.Comment, gas, seqno, expiry, s.testnet)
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

// engineTransferBody assembles the unsigned wallet-engine body. It is exported
// indirectly through the package tests, which pin the exact wire layout a
// client would otherwise have to reproduce.
func engineTransferBody(dst *address.Address, totalNanoton int64, comment string, gas ton.GasPolicy, seqno, expiry uint32, testnet bool) (*cell.Cell, error) {
	msg := tlb.InternalMessage{
		DstAddr: dst,
		Amount:  tlb.FromNanoTONU(uint64(totalNanoton)),
		Bounce:  gas.Bounce,
		Body:    transferCommentCell(comment),
	}
	msgCell, err := tlb.ToCell(msg)
	if err != nil {
		return nil, err
	}
	return cell.BeginCell().
		MustStoreUInt(uint64(engineTransferOp), 32).
		MustStoreUInt(engineWalletID(testnet), 32).
		MustStoreUInt(uint64(expiry), 32).
		MustStoreUInt(uint64(seqno), 32).
		MustStoreUInt(uint64(gas.SendMode), 8).
		MustStoreRef(msgCell).
		EndCell(), nil
}

// transferCommentCell encodes the optional text note as a TON comment: an op-0
// prefix followed by a snake-encoded string. An empty note yields nil so the
// message carries no body reference.
func transferCommentCell(comment string) *cell.Cell {
	comment = sanitizeTransferComment(comment)
	if comment == "" {
		return nil
	}
	b := cell.BeginCell().MustStoreUInt(0, 32)
	if err := b.StoreStringSnake(comment); err != nil {
		return nil
	}
	return b.EndCell()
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
