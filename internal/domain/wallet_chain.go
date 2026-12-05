package domain

// WalletChainTransaction is a durable record of one wallet movement telesrv
// submitted or observed, indexed by the identifiers the client already holds:
// the random_id it sent (returned as the transaction ID) and the message hash
// it received (returned in updateSentWalletTransaction). It exists so
// wallet.getTransactionsByIDs / getTransactionsByMsgHash can resolve a
// transaction a user deep-links to, without a full chain index.
type WalletChainTransaction struct {
	ID            int64
	UserID        int64
	RandomID      int64
	MsgHash       string
	PeerUserID    int64
	PeerAddress   string
	Comment       string
	AmountNanoton int64 // signed from the owner's perspective
	Incoming      bool
	Date          int
	// StakingAction is set for a Layer 236 staking movement
	// ("deposit"/"withdraw"/"withdraw_pending"); it renders the transaction's
	// peer as walletTransactionPeerStaking rather than a user/address.
	StakingAction string
}
