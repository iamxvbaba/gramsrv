package ton

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/xssnick/tonutils-go/address"
	"github.com/xssnick/tonutils-go/tlb"
	"github.com/xssnick/tonutils-go/tvm/cell"
)

// This file is the single source of truth for the revision-00 "wallet engine"
// contract: its address derivation and the exact wire layout of an outgoing
// transfer. The wallet signer and the offline chain simulator both use it, so a
// change to the contract cannot drift between them.

// WalletEngineTransferOp is the opcode that starts a wallet-engine transfer
// body. The wallet id, expiry, sequence number, send mode and the internal
// message reference follow it.
const WalletEngineTransferOp uint32 = 0x63896e75

// Trampoline and revision-00 data layout match wallet-engine's public state
// derivation. A rotated signing key MUST NOT be used as an address anchor.
const trampolineBOC = "te6ccgEBAQEAGgAAMP8AIJgh10mDCLnyQN+Ahfgz0O0eIO1T2Q=="
const trampolineHash = "9149ae51c1e4689710cebf7830297b16acfbadb363a920a537893e7ffeeca768"

// ErrWalletEngine reports a malformed wallet-engine message or key.
var ErrWalletEngine = errors.New("invalid wallet engine message")

// WalletEngineWalletID is the revision-00 wallet id. Testnet uses a distinct id
// so a testnet wallet never collides with its mainnet sibling.
func WalletEngineWalletID(testnet bool) uint64 {
	if testnet {
		return 0x7fff7ffd
	}
	return 0x7fff7f11
}

// WalletEngineAccount derives the revision-00 account (its StateInit and
// address) from its ANCHOR key. It does not infer a rotated account's address
// from its current signing key. The StateInit is what a not-yet-deployed wallet
// must carry on its first outgoing external message.
func WalletEngineAccount(anchorKey []byte, testnet bool) (*tlb.StateInit, *address.Address, error) {
	if len(anchorKey) != ed25519.PublicKeySize {
		return nil, nil, fmt.Errorf("%w: anchor key must be 32 bytes", ErrWalletEngine)
	}
	boc, err := base64.StdEncoding.DecodeString(trampolineBOC)
	if err != nil {
		return nil, nil, err
	}
	code, err := cell.FromBOC(boc)
	if err != nil {
		return nil, nil, err
	}
	expected, _ := hex.DecodeString(trampolineHash)
	if !bytes.Equal(code.Hash(), expected) {
		return nil, nil, errors.New("wallet trampoline hash mismatch")
	}
	data := cell.BeginCell().MustStoreUInt(0, 8).MustStoreUInt(0, 32).MustStoreUInt(WalletEngineWalletID(testnet), 32).MustStoreSlice(anchorKey, 256).EndCell()
	stateInit := &tlb.StateInit{Code: code, Data: data}
	init, err := tlb.ToCell(stateInit)
	if err != nil {
		return nil, nil, err
	}
	addr := address.NewAddress(0, 0, init.Hash())
	addr.SetTestnetOnly(testnet)
	return stateInit, addr, nil
}

// WalletEngineTransfer is the decoded content of a wallet-engine transfer.
type WalletEngineTransfer struct {
	WalletID      uint64
	Expiry        uint32
	Seqno         uint32
	SendMode      uint8
	Dest          *address.Address
	AmountNanoton int64
	Bounce        bool
	Comment       string
	// Body is the internal message body cell, when present. It carries a text
	// comment, an NFT transfer, or nothing.
	Body *cell.Cell
	// Signature is present only when decoded from a signed external message.
	Signature []byte
}

// BuildWalletEngineTransferBody assembles the unsigned wallet-engine body with
// a text comment. It is what a signer hashes and signs; the offline simulator
// parses the same layout.
func BuildWalletEngineTransferBody(dest *address.Address, amountNanoton int64, comment string, seqno, expiry uint32, sendMode uint8, bounce, testnet bool) (*cell.Cell, error) {
	return BuildWalletEngineTransferBodyWithBody(dest, amountNanoton, walletEngineCommentCell(comment), seqno, expiry, sendMode, bounce, testnet)
}

// BuildWalletEngineTransferBodyWithBody assembles the wallet-engine body with an
// arbitrary internal-message body (a comment, an NFT transfer, a jetton
// transfer, ...). The body is referenced from the internal message.
func BuildWalletEngineTransferBodyWithBody(dest *address.Address, amountNanoton int64, body *cell.Cell, seqno, expiry uint32, sendMode uint8, bounce, testnet bool) (*cell.Cell, error) {
	if dest == nil || amountNanoton < 0 {
		return nil, fmt.Errorf("%w: bad transfer parameters", ErrWalletEngine)
	}
	msg := tlb.InternalMessage{
		DstAddr: dest,
		Amount:  tlb.FromNanoTONU(uint64(amountNanoton)),
		Bounce:  bounce,
		Body:    body,
	}
	msgCell, err := tlb.ToCell(msg)
	if err != nil {
		return nil, err
	}
	return cell.BeginCell().
		MustStoreUInt(uint64(WalletEngineTransferOp), 32).
		MustStoreUInt(WalletEngineWalletID(testnet), 32).
		MustStoreUInt(uint64(expiry), 32).
		MustStoreUInt(uint64(seqno), 32).
		MustStoreUInt(uint64(sendMode), 8).
		MustStoreRef(msgCell).
		EndCell(), nil
}

func walletEngineCommentCell(comment string) *cell.Cell {
	if comment == "" {
		return nil
	}
	b := cell.BeginCell().MustStoreUInt(0, 32)
	if err := b.StoreStringSnake(comment); err != nil {
		return nil
	}
	return b.EndCell()
}

// ParseWalletEngineExternal decodes a signed external message produced by a
// wallet-engine account. It does not verify the signature: callers that need
// authenticity obtain the account's public key from validated state.
func ParseWalletEngineExternal(msg *tlb.ExternalMessage) (WalletEngineTransfer, error) {
	if msg == nil || msg.Body == nil {
		return WalletEngineTransfer{}, fmt.Errorf("%w: empty external message", ErrWalletEngine)
	}
	parser, err := msg.Body.BeginParse()
	if err != nil {
		return WalletEngineTransfer{}, err
	}
	signature, err := parser.LoadSlice(512)
	if err != nil {
		return WalletEngineTransfer{}, err
	}
	bodyCell, err := parser.LoadRefCell()
	if err != nil {
		return WalletEngineTransfer{}, err
	}
	transfer, err := ParseWalletEngineBody(bodyCell)
	if err != nil {
		return WalletEngineTransfer{}, err
	}
	transfer.Signature = signature
	return transfer, nil
}

// ParseWalletEngineBody decodes the unsigned wallet-engine body.
func ParseWalletEngineBody(body *cell.Cell) (WalletEngineTransfer, error) {
	if body == nil {
		return WalletEngineTransfer{}, fmt.Errorf("%w: empty body", ErrWalletEngine)
	}
	parser, err := body.BeginParse()
	if err != nil {
		return WalletEngineTransfer{}, err
	}
	op, err := parser.LoadUInt(32)
	if err != nil || op != uint64(WalletEngineTransferOp) {
		return WalletEngineTransfer{}, fmt.Errorf("%w: unexpected opcode", ErrWalletEngine)
	}
	walletID, err := parser.LoadUInt(32)
	if err != nil {
		return WalletEngineTransfer{}, err
	}
	expiry, err := parser.LoadUInt(32)
	if err != nil {
		return WalletEngineTransfer{}, err
	}
	seqno, err := parser.LoadUInt(32)
	if err != nil {
		return WalletEngineTransfer{}, err
	}
	sendMode, err := parser.LoadUInt(8)
	if err != nil {
		return WalletEngineTransfer{}, err
	}
	msgCell, err := parser.LoadRefCell()
	if err != nil {
		return WalletEngineTransfer{}, err
	}
	msgParser, err := msgCell.BeginParse()
	if err != nil {
		return WalletEngineTransfer{}, err
	}
	var internal tlb.InternalMessage
	if err := tlb.LoadFromCell(&internal, msgParser); err != nil {
		return WalletEngineTransfer{}, err
	}
	out := WalletEngineTransfer{
		WalletID: walletID,
		Expiry:   uint32(expiry),
		Seqno:    uint32(seqno),
		SendMode: uint8(sendMode),
		Dest:     internal.DstAddr,
		Bounce:   internal.Bounce,
		Body:     internal.Body,
	}
	nano := internal.Amount.Nano()
	if nano == nil || !nano.IsInt64() || nano.Sign() < 0 {
		return WalletEngineTransfer{}, fmt.Errorf("%w: bad amount", ErrWalletEngine)
	}
	out.AmountNanoton = nano.Int64()
	if internal.Body != nil {
		if comment, err := parseWalletEngineComment(internal.Body); err == nil {
			out.Comment = comment
		}
	}
	return out, nil
}

func parseWalletEngineComment(body *cell.Cell) (string, error) {
	parser, err := body.BeginParse()
	if err != nil {
		return "", err
	}
	op, err := parser.LoadUInt(32)
	if err != nil || op != 0 {
		return "", fmt.Errorf("%w: not a text comment", ErrWalletEngine)
	}
	return parser.LoadStringSnake()
}
