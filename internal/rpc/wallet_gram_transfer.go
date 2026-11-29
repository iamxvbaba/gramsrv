package rpc

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"github.com/iamxvbaba/td/proto"
	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tgerr"
	"github.com/iamxvbaba/td/tlprofile"
	"strconv"
	walletapp "telesrv/internal/app/wallet"
	"telesrv/internal/domain"
	"telesrv/internal/ton"
	"time"
)

func (r *Router) onWalletSendTransfer(ctx context.Context, req *tg.WalletSendTransferRequest) (any, error) {
	uid, key, err := r.walletCaller(ctx, "transfer", 60)
	if err != nil {
		return nil, err
	}
	if req == nil || req.RandomID == 0 {
		return nil, inputRequestInvalidErr()
	}
	data := req.GetDataNormal()
	// A gasless transfer is the same movement: the custodial server wallet already
	// sponsors the fee, so the gasless payload carries the transfer envelope.
	// Only a deployment with a real chain can honour it.
	if gasless, ok := req.GetDataGasless(); ok && len(gasless) != 0 {
		if chain, isChain := r.deps.Wallet.(WalletOnChainService); !isChain || !chain.OnChainEnabled() {
			return nil, notImplementedErr()
		}
		data = gasless
	}
	if len(data) == 0 {
		return nil, inputRequestInvalidErr()
	}
	if req.UserID == nil {
		return nil, inputRequestInvalidErr()
	}
	recipient, found, err := r.userFromInput(ctx, uid, req.UserID)
	if err != nil {
		return nil, internalErr()
	}
	if !found || recipient.ID <= 0 || recipient.ID == uid || recipient.Bot || recipient.Deleted {
		return nil, userIDInvalidErr()
	}
	blocked, err := r.peerBlocksUser(ctx, uid, recipient.ID)
	if err != nil {
		return nil, err
	}
	if blocked {
		return nil, userIsBlockedErr()
	}
	transfers, ok := r.deps.Wallet.(WalletTransferService)
	if !ok {
		return nil, walletTransferErr(walletapp.ErrTransferDisabled)
	}
	intent, err := walletapp.ParseTransferBody(data)
	if err != nil {
		return nil, walletTransferErr(err)
	}
	defer clear(intent.TmpPassword)
	if intent.RecipientUserID != recipient.ID || intent.RandomID != req.RandomID {
		return nil, inputRequestInvalidErr()
	}
	commandKey := fmt.Sprintf("wallet-transfer:%d:%d", uid, req.RandomID)
	// The recipient's wallet address travels with the message, so the chat
	// shows where the money arrived.
	peerAddress := ""
	if r.deps.Wallet != nil {
		if links, linkErr := r.deps.Wallet.Links(ctx, []int64{recipient.ID}); linkErr == nil {
			for _, candidate := range links {
				peerAddress = candidate.Address
			}
		}
	}
	// When the real TON network is wired, the transfer is executed on-chain
	// from the sender's custodial wallet instead of the local ledger.
	if chain, ok := r.deps.Wallet.(WalletOnChainService); ok && chain.OnChainEnabled() {
		return r.onWalletSendTransferOnChain(ctx, uid, key, recipient.ID, intent, peerAddress, data, chain)
	}
	transfer, err := transfers.TransferWalletGram(ctx, domain.WalletGramTransferRequest{
		AuthorizationHash: sha256.Sum256(intent.TmpPassword),
		FromUserID:        uid,
		ToUserID:          recipient.ID,
		AmountNanoton:     intent.AmountNanoton,
		Reason:            domain.StarsReasonTransfer,
		PeerAddress:       peerAddress,
		Comment:           intent.Comment,
		Date:              int(r.clock.Now().Unix()),
		Title:             "Wallet transfer",
		CommandKey:        commandKey,
		OriginAuthKeyID:   key,
		OriginSessionID:   sessionIDOrZero(ctx),
	})
	if err != nil {
		return nil, walletTransferErr(err)
	}
	// The service message is the answer's payload: the sender's client sees
	// the transfer as a message in the conversation, exactly as it will see it
	// in the chat with the receiver.
	updates := r.starGiftSendUpdates(ctx, uid, transfer.Send)
	// Replays preserve the address saved with the original receipt.
	if media := transfer.Send.SenderMessage.Media; media != nil && media.ServiceAction != nil && media.ServiceAction.GramTransfer != nil {
		peerAddress = media.ServiceAction.GramTransfer.PeerAddress
	}
	hash := sha256.Sum256(data)
	receipt := &tg.UpdateSentWalletTransaction{MsgHash: base64.StdEncoding.EncodeToString(hash[:])}
	receipt.SetTransaction(gramTransferTransactionFromLedger(domain.TonTransaction{ID: transfer.TransactionID, Amount: -intent.AmountNanoton, Date: transfer.Date, Peer: domain.Peer{Type: domain.PeerTypeUser, ID: recipient.ID}, Comment: intent.Comment}, map[int64]string{recipient.ID: peerAddress}))
	updates.Updates = append(updates.Updates, receipt)
	for _, userID := range []int64{uid, recipient.ID} {
		current, balance, exists, stateErr := r.deps.Wallet.State(ctx, userID)
		if stateErr != nil || !exists {
			continue
		}
		state := &tg.UpdateWalletState{State: &tg.WalletState{Address: current.Address, PublicKey: current.PublicKey, Balance: balance}}
		if userID == uid {
			updates.Updates = append(updates.Updates, state)
		}
		// Balance pushes are best-effort hints. The durable chat/ledger receipt
		// is committed above; wallet.getState recovers the balance after reconnect.
		if hub, ok := r.deps.Sessions.(SemanticTransientSessionBinder); ok {
			_, _ = hub.PushToUserTransientCompatible(ctx, userID, tlprofile.SemanticTypeUpdateWalletState, proto.MessageFromServer, &tg.Updates{Updates: []tg.UpdateClass{state}, Date: int(r.clock.Now().Unix())}, time.Second)
		}
	}

	return updates, nil
}

// onWalletGaslessInfo reports the gasless capability. telesrv does not run a
// relayer: an on-chain transfer's fee is paid from the sender's own custodial
// wallet, so there is no free rail to advertise. Reporting it unavailable is the
// honest answer; claiming it available made the client show "free transfers"
// while the wallet's balance dropped by amount plus fee.
func (r *Router) onWalletGaslessInfo(ctx context.Context) (any, error) {
	if _, _, err := r.walletCaller(ctx, "gasless-info", 30); err != nil {
		return nil, err
	}
	info := &tg.UpdateWalletGaslessInfo{}
	return &tg.Updates{Updates: []tg.UpdateClass{info}, Date: int(r.clock.Now().Unix())}, nil
}

func walletTransferErr(err error) error {
	switch {
	case errors.Is(err, walletapp.ErrTransferDisabled), errors.Is(err, domain.ErrWalletTransferStartingGrant):
		return tgerr.New(400, "WALLET_TRANSFER_DISABLED")
	case errors.Is(err, domain.ErrWalletTransferRecipientBlocked):
		return userIsBlockedErr()
	case errors.Is(err, walletapp.ErrInvalidTransferBody):
		return tgerr.New(400, "WALLET_TRANSFER_AUTH_REQUIRED")
	case errors.Is(err, domain.ErrTmpPasswordInvalid):
		return tgerr.New(400, "TMP_PASSWORD_INVALID")
	case errors.Is(err, domain.ErrStarGiftIdempotencyConflict):
		return tgerr.New(400, "RANDOM_ID_DUPLICATE")
	case errors.Is(err, domain.ErrStarsInsufficient):
		return balanceTooLowErr()
	case errors.Is(err, domain.ErrStarGiftOwnerInvalid):
		return inputRequestInvalidErr()
	}
	return internalErr()
}

// WalletOnChainService is implemented by app/wallet when a real TON network is
// configured. It executes the custodial transfer on-chain from the sender's
// server-held wallet; the local ledger is bypassed.
type WalletOnChainService interface {
	OnChainEnabled() bool
	TransferOnChain(ctx context.Context, req walletapp.ChainTransferRequest) (walletapp.ChainTransferResult, error)
}

// onWalletSendTransferOnChain is the real-network counterpart of the ledger
// path above. It authorizes the one-use tmp password, requires the recipient to
// have a wallet binding, submits the signed transfer and returns the sender's
// receipt. Chat service messages are not fabricated here: an on-chain transfer
// is real money movement, not a local ledger entry, and its history is the
// chain. Clients recover the balance from wallet.getState after reconnect.
func (r *Router) onWalletSendTransferOnChain(ctx context.Context, uid int64, key [8]byte, recipientID int64, intent walletapp.TransferIntent, peerAddress string, data []byte, chain WalletOnChainService) (any, error) {
	if r.deps.Account == nil {
		return nil, internalErr()
	}
	now := r.clock.Now()
	// A retry of a movement this server already submitted returns the stored
	// receipt instead of signing a second transfer. The record is keyed by
	// (user, random_id), so the same client request is answered once.
	if r.deps.ChainTransactions != nil {
		if stored, err := r.deps.ChainTransactions.WalletChainTransactionsByIDs(ctx, uid, []string{strconv.FormatInt(intent.RandomID, 10)}); err == nil {
			for _, tx := range stored {
				if tx.RandomID == intent.RandomID && !tx.Incoming && tx.MsgHash != "" {
					return r.chainTransferUpdates(ctx, uid, recipientID, tx.RandomID, tx.MsgHash, tx.PeerAddress, tx.Comment, -tx.AmountNanoton, tx.Date), nil
				}
			}
		}
	}
	// The tmp password is one-use. Consuming it here is what makes the request
	// non-replayable: a second attempt with the same proof finds no grant. The
	// ledger path consumes it inside the debit transaction; the chain path has no
	// such transaction, so it consumes the grant explicitly before signing.
	//
	// Validate everything that can be checked without spending the grant first, so
	// a bad recipient does not burn the user's one-time proof.
	if peerAddress == "" {
		// Nowhere to send: the recipient has no wallet binding.
		return nil, inputRequestInvalidErr()
	}
	if err := r.deps.Account.ConsumeTmpPassword(ctx, uid, key, intent.TmpPassword, now); err != nil {
		return nil, walletTransferErr(err)
	}
	result, err := chain.TransferOnChain(ctx, walletapp.ChainTransferRequest{
		FromUserID:    uid,
		ToAddress:     peerAddress,
		AmountNanoton: intent.AmountNanoton,
		Comment:       intent.Comment,
		RandomID:      intent.RandomID,
	})
	if err != nil {
		return nil, walletChainTransferErr(err)
	}
	debit := result.TotalDebitNanoton
	if debit <= 0 {
		debit = intent.AmountNanoton
	}
	hash := sha256.Sum256(data)
	msgHash := base64.StdEncoding.EncodeToString(hash[:])
	date := int(now.Unix())
	// Record the movement so getTransactionsByIDs / ByMsgHash can resolve it by
	// the identifiers the client already holds. The transfer is already
	// submitted, so a record failure must not fail the send.
	if r.deps.ChainTransactions != nil {
		_ = r.deps.ChainTransactions.RecordWalletChainTransaction(ctx, domain.WalletChainTransaction{
			UserID: uid, RandomID: intent.RandomID,
			MsgHash:       msgHash,
			PeerUserID:    recipientID,
			PeerAddress:   peerAddress,
			Comment:       intent.Comment,
			AmountNanoton: -debit,
			Incoming:      false,
			Date:          date,
		})
	}
	return r.chainTransferUpdates(ctx, uid, recipientID, intent.RandomID, msgHash, peerAddress, intent.Comment, debit, date), nil
}

// chainTransferUpdates builds the sent-transaction receipt and the sender's
// balance push for one on-chain movement. amountNanoton is the positive amount
// the sender's wallet debited (amount plus any attached forward value).
func (r *Router) chainTransferUpdates(ctx context.Context, uid, recipientID, randomID int64, msgHash, peerAddress, comment string, amountNanoton int64, date int) *tg.Updates {
	txn := tg.WalletTransaction{
		ID:       strconv.FormatInt(randomID, 10),
		Amount:   -amountNanoton,
		Date:     date,
		Incoming: false,
		Peer:     &tg.WalletTransactionPeerUser{UserID: recipientID, Address: peerAddress},
	}
	if comment != "" {
		txn.SetComment(comment)
	}
	receipt := &tg.UpdateSentWalletTransaction{MsgHash: msgHash}
	receipt.SetTransaction(txn)
	updates := &tg.Updates{Updates: []tg.UpdateClass{receipt}, Date: date}
	for _, userID := range []int64{uid, recipientID} {
		current, balance, exists, stateErr := r.deps.Wallet.State(ctx, userID)
		if stateErr != nil || !exists {
			continue
		}
		state := &tg.UpdateWalletState{State: &tg.WalletState{Address: current.Address, PublicKey: current.PublicKey, Balance: balance}}
		if userID == uid {
			updates.Updates = append(updates.Updates, state)
		}
		if hub, ok := r.deps.Sessions.(SemanticTransientSessionBinder); ok {
			_, _ = hub.PushToUserTransientCompatible(ctx, userID, tlprofile.SemanticTypeUpdateWalletState, proto.MessageFromServer, &tg.Updates{Updates: []tg.UpdateClass{state}, Date: date}, time.Second)
		}
	}
	return updates
}

func walletChainTransferErr(err error) error {
	switch {
	case errors.Is(err, walletapp.ErrChainInsufficient):
		return balanceTooLowErr()
	case errors.Is(err, walletapp.ErrChainKeyMissing), errors.Is(err, walletapp.ErrChainDisabled):
		// The wallet was imported (no server-held key), so telesrv cannot sign.
		return tgerr.New(400, "WALLET_TRANSFER_DISABLED")
	case errors.Is(err, walletapp.ErrChainInvalidRequest):
		return inputRequestInvalidErr()
	case errors.Is(err, domain.ErrTmpPasswordInvalid):
		return tgerr.New(400, "TMP_PASSWORD_INVALID")
	case errors.Is(err, ton.ErrUnavailable):
		return tgerr.New(503, "WALLET_PROVIDER_UNAVAILABLE")
	}
	return internalErr()
}

func gramTransferTransactionFromLedger(txn domain.TonTransaction, peerAddresses map[int64]string) tg.WalletTransaction {
	address := ""
	if txn.Peer.Type == domain.PeerTypeUser {
		address = peerAddresses[txn.Peer.ID]
	}
	item := tg.WalletTransaction{
		ID:       strconv.FormatInt(txn.ID, 10),
		Amount:   txn.Amount,
		Date:     txn.Date,
		Incoming: txn.Amount > 0,
		Peer:     &tg.WalletTransactionPeerUser{UserID: txn.Peer.ID, Address: address},
	}
	if txn.Comment != "" {
		item.SetComment(txn.Comment)
	}
	return item
}
