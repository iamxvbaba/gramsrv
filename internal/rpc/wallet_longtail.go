package rpc

import (
	"bytes"
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tgerr"
	"github.com/iamxvbaba/td/tlprofile"

	walletapp "telesrv/internal/app/wallet"
	"telesrv/internal/domain"
)

// WalletStreamService is implemented by app/wallet to issue the short-lived URL
// the client opens to receive wallet updates.
type WalletStreamService interface {
	IssueStreamURL(ctx context.Context, userID int64, baseURL string) (string, int, error)
}

func (r *Router) onToncenterStreamingURL(ctx context.Context) (any, error) {
	uid, _, err := r.walletCaller(ctx, "toncenter-stream", 60)
	if err != nil {
		return nil, err
	}
	svc, ok := r.deps.Wallet.(WalletStreamService)
	if !ok || strings.TrimSpace(r.cfg.PublicBaseURL) == "" {
		return nil, r.walletCapabilityUnsupported(ctx, "toncenter-stream", 1)
	}
	url, expires, err := svc.IssueStreamURL(ctx, uid, r.cfg.PublicBaseURL)
	if err != nil {
		switch {
		case errors.Is(err, walletapp.ErrStreamUnavailable), errors.Is(err, walletapp.ErrChainDisabled):
			return nil, r.walletCapabilityUnsupported(ctx, "toncenter-stream", 1)
		case errors.Is(err, domain.ErrWalletProofInvalid):
			return nil, tgerr.New(400, "WALLET_UNAVAILABLE")
		}
		return nil, internalErr()
	}
	return &tg.ToncenterStreamingURL{URL: url, Expires: expires}, nil
}

// WalletBackupService is implemented by app/wallet to store and relay the
// client's encrypted secret-phrase backup.
type WalletBackupService interface {
	EnableBackup(ctx context.Context, userID int64, parts [][]byte, newPublicKey []byte) (domain.WalletLink, int64, error)
	DisableBackup(ctx context.Context, userID int64) (domain.WalletLink, int64, error)
	Backup(ctx context.Context, userID int64) (domain.WalletBackup, bool, error)
	BackupDC() int
	// VerifyOwnership re-verifies and consumes a fresh ownership proof, so each
	// management action requires key possession and a proof cannot be replayed.
	VerifyOwnership(ctx context.Context, userID int64, key [8]byte, timestamp int, signature []byte) error
}

// requireWalletManagementAuth gates a destructive wallet action on either a
// verified 2FA password or a fresh (one-time) ownership proof, matching
// wallet.replaceWallet. Buying one's way past the wallet key is not enough to
// destroy or replace the recovery material; after a proof-gated action the
// client must request a new challenge before another management action.
func (r *Router) requireWalletManagementAuth(ctx context.Context, uid int64, key [8]byte, password tg.InputCheckPasswordSRPClass, passwordProvided bool, proof tg.WalletOwnershipProof) error {
	if passwordProvided {
		if r.deps.Account == nil {
			return internalErr()
		}
		if err := r.deps.Account.CheckPassword(ctx, uid, domainPasswordCheck(password)); err != nil {
			return passwordErr(err)
		}
		return nil
	}
	svc, ok := r.deps.Wallet.(WalletBackupService)
	if !ok {
		return r.walletCapabilityUnsupported(ctx, "backup-auth", 1)
	}
	if err := svc.VerifyOwnership(ctx, uid, key, proof.Timestamp, proof.Signature); err != nil {
		return walletRPCError(err)
	}
	return nil
}

// walletStateWithCapabilities renders the wallet state including the backup
// capability flags, so the client shows (or hides) the backup/export actions
// based on what the deployment actually stored.
func (r *Router) walletStateWithCapabilities(ctx context.Context, uid int64, link domain.WalletLink, balance int64) *tg.WalletState {
	state := &tg.WalletState{Address: link.Address, PublicKey: link.PublicKey, Balance: balance}
	if backup, ok := r.deps.Wallet.(WalletBackupService); ok {
		state.SetCanEnableBackup(true)
		if stored, found, err := backup.Backup(ctx, uid); err == nil && found && stored.Enabled {
			state.SetBackupEnabled(true)
			state.SetCanExportPhrase(true)
		}
	}
	return state
}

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

	// Encrypted-phrase backup: telesrv stores the client's opaque shards and
	// relays them back. It needs no key derivation, so it works for imported
	// wallets whose owner holds the phrase. Refused when no backup store is
	// configured.
	registerRPC[*tg.WalletEnableBackupRequest](d, tlprofile.SemanticMethodWalletEnableBackup, func(ctx context.Context, req *tg.WalletEnableBackupRequest) (any, error) {
		uid, key, err := r.walletCaller(ctx, "backup-enable", 5)
		if err != nil {
			return nil, err
		}
		backup, ok := r.deps.Wallet.(WalletBackupService)
		if !ok {
			return nil, r.walletCapabilityUnsupported(ctx, "backup-enable", 1)
		}
		// Replacing the recovery material needs proof of key possession.
		if err := r.requireWalletManagementAuth(ctx, uid, key, nil, false, req.Proof); err != nil {
			return nil, err
		}
		var newPublicKey []byte
		if v, ok := req.GetNewPublicKey(); ok {
			newPublicKey = v
		}
		link, balance, err := backup.EnableBackup(ctx, uid, req.Parts, newPublicKey)
		if err != nil {
			return nil, walletRPCError(err)
		}
		return r.walletStateWithCapabilities(ctx, uid, link, balance), nil
	})
	registerRPC[*tg.WalletDisableBackupRequest](d, tlprofile.SemanticMethodWalletDisableBackup, func(ctx context.Context, req *tg.WalletDisableBackupRequest) (any, error) {
		uid, key, err := r.walletCaller(ctx, "backup-disable", 5)
		if err != nil {
			return nil, err
		}
		backup, ok := r.deps.Wallet.(WalletBackupService)
		if !ok {
			return nil, r.walletCapabilityUnsupported(ctx, "backup-disable", 1)
		}
		// Destroying the recovery material needs a 2FA password or a proof.
		password, passwordProvided := req.GetPassword()
		if err := r.requireWalletManagementAuth(ctx, uid, key, password, passwordProvided, req.Proof); err != nil {
			return nil, err
		}
		link, balance, err := backup.DisableBackup(ctx, uid)
		if err != nil {
			return nil, walletRPCError(err)
		}
		return r.walletStateWithCapabilities(ctx, uid, link, balance), nil
	})
	registerRPC[*tg.WalletExportSecretPhraseRequest](d, tlprofile.SemanticMethodWalletExportSecretPhrase, func(ctx context.Context, _ *tg.WalletExportSecretPhraseRequest) (any, error) {
		uid, _, err := r.walletCaller(ctx, "phrase-export", 5)
		if err != nil {
			return nil, err
		}
		backup, ok := r.deps.Wallet.(WalletBackupService)
		if !ok {
			return nil, r.walletCapabilityUnsupported(ctx, "phrase-export", 1)
		}
		stored, found, err := backup.Backup(ctx, uid)
		if err != nil {
			return nil, internalErr()
		}
		if !found || !stored.Enabled {
			return nil, tgerr.New(400, "WALLET_UNAVAILABLE")
		}
		return &tg.WalletSecretPhraseParts{Token: stored.Token, DCs: []int{backup.BackupDC()}}, nil
	})
	registerRPC[*tg.WalletFetchEncryptedSecretPhrasePartRequest](d, tlprofile.SemanticMethodWalletFetchEncryptedSecretPhrasePart, func(ctx context.Context, req *tg.WalletFetchEncryptedSecretPhrasePartRequest) (any, error) {
		uid, _, err := r.walletCaller(ctx, "phrase-fetch", 5)
		if err != nil {
			return nil, err
		}
		backup, ok := r.deps.Wallet.(WalletBackupService)
		if !ok {
			return nil, r.walletCapabilityUnsupported(ctx, "phrase-fetch", 1)
		}
		stored, found, err := backup.Backup(ctx, uid)
		if err != nil {
			return nil, internalErr()
		}
		if !found || !stored.Enabled || stored.Token != req.Token {
			return nil, tgerr.New(400, "WALLET_UNAVAILABLE")
		}
		if len(req.PublicKey) != 0 && !bytes.Equal(req.PublicKey, stored.PublicKey) {
			return nil, tgerr.New(400, "WALLET_UNAVAILABLE")
		}
		return &tg.WalletEncryptedSecretPhrasePart{Data: bytes.Join(stored.Parts, nil)}, nil
	})
	registerRPC[*tg.WalletGetBackupHolderDCsRequest](d, tlprofile.SemanticMethodWalletGetBackupHolderDCs, func(ctx context.Context, _ *tg.WalletGetBackupHolderDCsRequest) (any, error) {
		uid, _, err := r.walletCaller(ctx, "backup-holders", 30)
		if err != nil {
			return nil, err
		}
		backup, ok := r.deps.Wallet.(WalletBackupService)
		if !ok {
			return []tg.WalletHolderDC{}, nil
		}
		stored, found, err := backup.Backup(ctx, uid)
		if err != nil {
			return nil, internalErr()
		}
		if !found || !stored.Enabled {
			return []tg.WalletHolderDC{}, nil
		}
		return []tg.WalletHolderDC{{DC: backup.BackupDC(), PublicKey: stored.PublicKey}}, nil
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
		if r.deps.LocalWalletCards != nil {
			return r.setLocalWalletCard(ctx, uid, link.Address, balance, req)
		}
		card := &tg.WalletCard{Address: link.Address, Balance: balance}
		r.applyWalletCardStaking(ctx, uid, card)
		return card, nil
	})

	// On-ramp: served from the configured gateways via app/onramp; fail-closed
	// when no gateway is wired.
	registerRPC[*tg.PaymentsGetOnrampAvailabilityRequest](d, tlprofile.SemanticMethodPaymentsGetOnrampAvailability, func(ctx context.Context, _ *tg.PaymentsGetOnrampAvailabilityRequest) (any, error) {
		return r.onPaymentsGetOnrampAvailability(ctx)
	})
	registerRPC[*tg.PaymentsGetOnrampBaseCurrenciesRequest](d, tlprofile.SemanticMethodPaymentsGetOnrampBaseCurrencies, func(ctx context.Context, req *tg.PaymentsGetOnrampBaseCurrenciesRequest) (any, error) {
		return r.onPaymentsGetOnrampBaseCurrencies(ctx, req)
	})
	registerRPC[*tg.PaymentsGetOnrampLimitsRequest](d, tlprofile.SemanticMethodPaymentsGetOnrampLimits, func(ctx context.Context, req *tg.PaymentsGetOnrampLimitsRequest) (any, error) {
		return r.onPaymentsGetOnrampLimits(ctx, req)
	})
	registerRPC[*tg.PaymentsGetOnrampQuoteRequest](d, tlprofile.SemanticMethodPaymentsGetOnrampQuote, func(ctx context.Context, req *tg.PaymentsGetOnrampQuoteRequest) (any, error) {
		return r.onPaymentsGetOnrampQuote(ctx, req)
	})
	registerRPC[*tg.PaymentsCreateOnrampSessionRequest](d, tlprofile.SemanticMethodPaymentsCreateOnrampSession, func(ctx context.Context, req *tg.PaymentsCreateOnrampSessionRequest) (any, error) {
		return r.onPaymentsCreateOnrampSession(ctx, req)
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
	switch {
	case tx.StakingAction != "":
		out.Peer = &tg.WalletTransactionPeerStaking{Action: walletStakingAction(tx.StakingAction)}
	case tx.PeerUserID > 0:
		out.Peer = &tg.WalletTransactionPeerUser{UserID: tx.PeerUserID, Address: tx.PeerAddress}
	default:
		out.Peer = &tg.WalletTransactionPeerUnsupported{}
	}
	if tx.Comment != "" {
		out.SetComment(tx.Comment)
	}
	return out
}

// walletStakingAction maps the stored action to its TL constructor. An unknown
// value is reported as a deposit rather than leaving the peer without an action.
func walletStakingAction(action string) tg.WalletStakingActionClass {
	switch action {
	case "withdraw":
		return &tg.WalletStakingActionWithdraw{}
	case "withdraw_pending":
		return &tg.WalletStakingActionWithdrawPending{}
	default:
		return &tg.WalletStakingActionDeposit{}
	}
}
