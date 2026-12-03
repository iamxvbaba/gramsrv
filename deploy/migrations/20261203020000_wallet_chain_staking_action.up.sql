-- Layer 236 wallet staking: mark a wallet movement as a staking action so
-- getTransactionsByMsgHash renders it as walletTransactionPeerStaking instead
-- of a user/address peer.
ALTER TABLE wallet_chain_transactions
    ADD COLUMN staking_action TEXT NOT NULL DEFAULT '';
