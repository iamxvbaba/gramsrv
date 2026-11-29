package rpc

import (
	"context"
	"strconv"

	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tlprofile"

	"telesrv/internal/domain"
)

// registerWalletLongtail registers the remaining wallet.* and onramp methods the
// client knows about. Leaving them unregistered makes every poll log an
// "Unhandled RPC (compatibility trace)" warning. Each answers honestly: the
// server-custodied wallet has no mnemonic backup, and there is no onramp
// provider, so those refuse or answer empty rather than pretending.
func (r *Router) registerWalletLongtail(d *tlprofile.Dispatcher) {
	registerRPC[*tg.WalletGetTransactionsByIDsRequest](d, tlprofile.SemanticMethodWalletGetTransactionsByIDs, func(ctx context.Context, req *tg.WalletGetTransactionsByIDsRequest) (any, error) {
		return r.onWalletTransactionsLookup(ctx, req.ID, nil)
	})
	registerRPC[*tg.WalletGetTransactionsByMsgHashRequest](d, tlprofile.SemanticMethodWalletGetTransactionsByMsgHash, func(ctx context.Context, req *tg.WalletGetTransactionsByMsgHashRequest) (any, error) {
		return r.onWalletTransactionsLookup(ctx, nil, req.MsgHash)
	})

	// A server-custodied wallet holds no exportable mnemonic, so backup and
	// phrase export are unavailable capabilities, not silent successes.
	registerRPC[*tg.WalletEnableBackupRequest](d, tlprofile.SemanticMethodWalletEnableBackup, func(ctx context.Context, _ *tg.WalletEnableBackupRequest) (any, error) {
		return nil, r.walletCapabilityUnsupported(ctx, "backup-enable", 5)
	})
	registerRPC[*tg.WalletDisableBackupRequest](d, tlprofile.SemanticMethodWalletDisableBackup, func(ctx context.Context, _ *tg.WalletDisableBackupRequest) (any, error) {
		return nil, r.walletCapabilityUnsupported(ctx, "backup-disable", 5)
	})
	registerRPC[*tg.WalletExportSecretPhraseRequest](d, tlprofile.SemanticMethodWalletExportSecretPhrase, func(ctx context.Context, _ *tg.WalletExportSecretPhraseRequest) (any, error) {
		return nil, r.walletCapabilityUnsupported(ctx, "phrase-export", 5)
	})
	registerRPC[*tg.WalletFetchEncryptedSecretPhrasePartRequest](d, tlprofile.SemanticMethodWalletFetchEncryptedSecretPhrasePart, func(ctx context.Context, _ *tg.WalletFetchEncryptedSecretPhrasePartRequest) (any, error) {
		return nil, r.walletCapabilityUnsupported(ctx, "phrase-fetch", 5)
	})
	registerRPC[*tg.WalletGetBackupHolderDCsRequest](d, tlprofile.SemanticMethodWalletGetBackupHolderDCs, func(ctx context.Context, _ *tg.WalletGetBackupHolderDCsRequest) (any, error) {
		if _, _, err := r.walletCaller(ctx, "backup-holders", 30); err != nil {
			return nil, err
		}
		return []tg.WalletHolderDC{}, nil
	})

	registerRPC[*tg.WalletSetCardStickersRequest](d, tlprofile.SemanticMethodWalletSetCardStickers, func(ctx context.Context, req *tg.WalletSetCardStickersRequest) (any, error) {
		uid, _, err := r.walletCaller(ctx, "card-stickers", 5)
		if err != nil {
			return nil, err
		}
		if len(req.Stickers) > 32 || len(req.BgNftAddress) > 256 {
			return nil, inputRequestInvalidErr()
		}
		link, balance, ok, stateErr := r.deps.Wallet.State(ctx, uid)
		if stateErr != nil {
			return nil, walletRPCError(stateErr)
		}
		if !ok {
			return &tg.WalletCard{}, nil
		}
		return &tg.WalletCard{Address: link.Address, Balance: balance}, nil
	})

	// No onramp provider is configured, so availability is refused honestly and
	// the list endpoints answer empty.
	registerRPC[*tg.PaymentsGetOnrampAvailabilityRequest](d, tlprofile.SemanticMethodPaymentsGetOnrampAvailability, func(ctx context.Context, _ *tg.PaymentsGetOnrampAvailabilityRequest) (any, error) {
		if _, _, err := r.walletCaller(ctx, "onramp", 60); err != nil {
			return nil, err
		}
		return &tg.OnrampAvailability{Allowed: false}, nil
	})
	registerRPC[*tg.PaymentsGetOnrampBaseCurrenciesRequest](d, tlprofile.SemanticMethodPaymentsGetOnrampBaseCurrencies, func(ctx context.Context, _ *tg.PaymentsGetOnrampBaseCurrenciesRequest) (any, error) {
		if _, _, err := r.walletCaller(ctx, "onramp", 60); err != nil {
			return nil, err
		}
		return []string{}, nil
	})
	registerRPC[*tg.PaymentsGetOnrampLimitsRequest](d, tlprofile.SemanticMethodPaymentsGetOnrampLimits, func(ctx context.Context, _ *tg.PaymentsGetOnrampLimitsRequest) (any, error) {
		return nil, r.walletCapabilityUnsupported(ctx, "onramp", 60)
	})
	registerRPC[*tg.PaymentsGetOnrampQuoteRequest](d, tlprofile.SemanticMethodPaymentsGetOnrampQuote, func(ctx context.Context, _ *tg.PaymentsGetOnrampQuoteRequest) (any, error) {
		return nil, r.walletCapabilityUnsupported(ctx, "onramp", 60)
	})
	registerRPC[*tg.PaymentsCreateOnrampSessionRequest](d, tlprofile.SemanticMethodPaymentsCreateOnrampSession, func(ctx context.Context, _ *tg.PaymentsCreateOnrampSessionRequest) (any, error) {
		return nil, r.walletCapabilityUnsupported(ctx, "onramp", 30)
	})
}

// onWalletTransactionsLookup answers getTransactionsByIDs / getTransactionsByMsgHash
// from the durable wallet-movement records, using the identifiers the client
// already holds. Movements telesrv did not record (pure inbound history) are not
// resolved, so the answer is exact rather than a guessed chain match.
func (r *Router) onWalletTransactionsLookup(ctx context.Context, ids, hashes []string) (any, error) {
	uid, _, err := r.walletCaller(ctx, "transactions", 60)
	if err != nil {
		return nil, err
	}
	if len(ids) > 100 || len(hashes) > 100 {
		return nil, inputRequestInvalidErr()
	}
	out := &tg.WalletTransactions{Transactions: []tg.WalletTransaction{}}
	if r.deps.ChainTransactions != nil {
		var found []domain.WalletChainTransaction
		if len(ids) > 0 {
			found, err = r.deps.ChainTransactions.WalletChainTransactionsByIDs(ctx, uid, ids)
			if err != nil {
				return nil, internalErr()
			}
		}
		if len(hashes) > 0 {
			more, hashErr := r.deps.ChainTransactions.WalletChainTransactionsByMsgHash(ctx, uid, hashes)
			if hashErr != nil {
				return nil, internalErr()
			}
			found = append(found, more...)
		}
		for _, tx := range found {
			out.Transactions = append(out.Transactions, walletChainTransactionToTL(tx))
		}
	}
	if r.deps.Wallet != nil {
		if _, balance, ok, stateErr := r.deps.Wallet.State(ctx, uid); stateErr == nil && ok {
			out.Balance = balance
		}
	}
	return out, nil
}

func walletChainTransactionToTL(tx domain.WalletChainTransaction) tg.WalletTransaction {
	out := tg.WalletTransaction{
		ID:       strconv.FormatInt(tx.RandomID, 10),
		Amount:   tx.AmountNanoton,
		Date:     tx.Date,
		Incoming: tx.Incoming,
	}
	if tx.PeerUserID > 0 {
		out.Peer = &tg.WalletTransactionPeerUser{UserID: tx.PeerUserID, Address: tx.PeerAddress}
	} else {
		out.Peer = &tg.WalletTransactionPeerUnsupported{}
	}
	if tx.Comment != "" {
		out.SetComment(tx.Comment)
	}
	return out
}
