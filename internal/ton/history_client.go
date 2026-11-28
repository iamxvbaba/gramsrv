package ton

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/xssnick/tonutils-go/address"
	"github.com/xssnick/tonutils-go/tlb"
	tonlib "github.com/xssnick/tonutils-go/ton"
	"github.com/xssnick/tonutils-go/tvm/cell"
)

// Transactions implements HistoryChain against a real lite server. It walks the
// account's transactions backwards from the newest one, extracts the value
// movements to and from the account, and returns them newest-first.
//
// The cursor anchors the next page at the transaction before the oldest one
// returned, so pages never overlap. A transport or proof error surfaces as
// ErrUnavailable; an account with no history is an empty page, not an error.
func (c *Client) Transactions(ctx context.Context, raw string, limit int, cursor string) ([]Transaction, string, error) {
	addr, err := ParseAddress(raw)
	if err != nil {
		return nil, "", err
	}
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	api, err := c.connect(ctx)
	if err != nil {
		return nil, "", err
	}
	ctx, cancel := context.WithTimeout(ctx, c.cfg.RequestTimeout)
	defer cancel()
	block, err := api.CurrentMasterchainInfo(ctx)
	if err != nil {
		return nil, "", fmt.Errorf("%w: masterchain info: %v", ErrUnavailable, err)
	}
	acc, err := api.GetAccount(ctx, block, addr)
	if err != nil {
		return nil, "", fmt.Errorf("%w: get account: %v", ErrUnavailable, err)
	}
	if acc == nil || !acc.IsActive || acc.LastTxLT == 0 {
		return []Transaction{}, "", nil
	}
	lt, hash, err := decodeHistoryCursor(cursor, acc.LastTxLT, acc.LastTxHash)
	if err != nil {
		return nil, "", err
	}
	txs, err := api.ListTransactions(ctx, addr, uint32(limit), lt, hash)
	if err != nil {
		if errors.Is(err, tonlib.ErrNoTransactionsWereFound) {
			return []Transaction{}, "", nil
		}
		return nil, "", fmt.Errorf("%w: list transactions: %v", ErrUnavailable, err)
	}
	moves := make([]Transaction, 0, len(txs))
	for _, tx := range txs {
		moves = append(moves, normalizeTransaction(addr, tx)...)
	}
	// ListTransactions returns the oldest transaction first; the wallet wants
	// newest first.
	slices.Reverse(moves)
	next := ""
	if len(txs) > 0 && txs[0].PrevTxLT != 0 {
		next = encodeHistoryCursor(txs[0].PrevTxLT, txs[0].PrevTxHash)
	}
	return moves, next, nil
}

func normalizeTransaction(account *address.Address, tx *tlb.Transaction) []Transaction {
	if tx == nil {
		return nil
	}
	key := account.String()
	date := int(tx.Now)
	var out []Transaction
	if tx.IO.In != nil {
		if im, ok := tx.IO.In.Msg.(*tlb.InternalMessage); ok && im.DstAddr != nil && im.DstAddr.String() == key {
			out = append(out, Transaction{
				Hash:          transactionHash(tx, 0),
				From:          addressString(im.SrcAddr),
				To:            key,
				AmountNanoton: nanoValue(im.Amount),
				Comment:       commentOf(im.Body),
				Date:          date,
			})
		}
	}
	if tx.IO.Out != nil {
		if msgs, err := tx.IO.Out.ToSlice(); err == nil {
			for i := range msgs {
				im, ok := msgs[i].Msg.(*tlb.InternalMessage)
				if !ok || im.SrcAddr == nil || im.SrcAddr.String() != key {
					continue
				}
				out = append(out, Transaction{
					Hash:          transactionHash(tx, i+1),
					From:          key,
					To:            addressString(im.DstAddr),
					AmountNanoton: nanoValue(im.Amount),
					Comment:       commentOf(im.Body),
					Date:          date,
				})
			}
		}
	}
	return out
}

func transactionHash(tx *tlb.Transaction, index int) string {
	if len(tx.Hash) == 0 {
		return strconv.FormatUint(tx.LT, 10) + ":" + strconv.Itoa(index)
	}
	return hex.EncodeToString(tx.Hash) + ":" + strconv.Itoa(index)
}

func addressString(a *address.Address) string {
	if a == nil {
		return ""
	}
	return a.String()
}

func nanoValue(c tlb.Coins) int64 {
	nano := c.Nano()
	if nano == nil || !nano.IsInt64() || nano.Sign() < 0 {
		return 0
	}
	return nano.Int64()
}

func commentOf(body *cell.Cell) string {
	if body == nil {
		return ""
	}
	parser, err := body.BeginParse()
	if err != nil {
		return ""
	}
	op, err := parser.LoadUInt(32)
	if err != nil || op != 0 {
		return ""
	}
	comment, err := parser.LoadStringSnake()
	if err != nil {
		return ""
	}
	return comment
}

// encodeHistoryCursor packs a transaction anchor into an opaque string.
func encodeHistoryCursor(lt uint64, hash []byte) string {
	return strconv.FormatUint(lt, 10) + ":" + hex.EncodeToString(hash)
}

// decodeHistoryCursor returns the anchor for the first page (the account's last
// transaction) when the cursor is empty.
func decodeHistoryCursor(cursor string, lastLT uint64, lastHash []byte) (uint64, []byte, error) {
	if strings.TrimSpace(cursor) == "" {
		return lastLT, lastHash, nil
	}
	ltPart, hashPart, ok := strings.Cut(cursor, ":")
	if !ok {
		return 0, nil, fmt.Errorf("%w: bad history cursor", ErrConfig)
	}
	lt, err := strconv.ParseUint(ltPart, 10, 64)
	if err != nil {
		return 0, nil, fmt.Errorf("%w: bad history cursor", ErrConfig)
	}
	hash, err := hex.DecodeString(hashPart)
	if err != nil {
		return 0, nil, fmt.Errorf("%w: bad history cursor", ErrConfig)
	}
	return lt, hash, nil
}
