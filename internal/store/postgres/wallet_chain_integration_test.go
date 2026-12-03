package postgres

import (
	"context"
	"testing"
	"time"

	"telesrv/internal/domain"
)

func TestWalletChainTransactionStorePostgres(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	store := NewWalletChainTransactionStore(pool)
	userID := time.Now().UnixNano()%1_000_000_000 + 7_000_000_000
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM wallet_chain_transactions WHERE user_id=$1`, userID)
	})

	record := domain.WalletChainTransaction{
		UserID: userID, RandomID: 77, MsgHash: "hash-77", PeerUserID: 7, PeerAddress: "EQ-peer",
		Comment: "hi", AmountNanoton: -1_000_000_000, Date: 1700000000, StakingAction: "deposit",
	}
	if err := store.RecordWalletChainTransaction(ctx, record); err != nil {
		t.Fatalf("record: %v", err)
	}
	// Re-recording the same random_id updates in place (idempotent).
	record.MsgHash = "hash-77b"
	record.AmountNanoton = -2_000_000_000
	if err := store.RecordWalletChainTransaction(ctx, record); err != nil {
		t.Fatalf("re-record: %v", err)
	}

	byIDs, err := store.WalletChainTransactionsByIDs(ctx, userID, []string{"77", "999"})
	if err != nil || len(byIDs) != 1 || byIDs[0].RandomID != 77 || byIDs[0].AmountNanoton != -2_000_000_000 {
		t.Fatalf("byIDs = %+v err=%v", byIDs, err)
	}
	if byIDs[0].StakingAction != "deposit" {
		t.Fatalf("staking action = %q, want deposit", byIDs[0].StakingAction)
	}
	byHash, err := store.WalletChainTransactionsByMsgHash(ctx, userID, []string{"hash-77b", "absent"})
	if err != nil || len(byHash) != 1 || byHash[0].RandomID != 77 {
		t.Fatalf("byMsgHash = %+v err=%v", byHash, err)
	}
	// Stale hash no longer resolves after the update.
	if stale, err := store.WalletChainTransactionsByMsgHash(ctx, userID, []string{"hash-77"}); err != nil || len(stale) != 0 {
		t.Fatalf("stale hash = %+v err=%v", stale, err)
	}
	// Cross-user isolation.
	if other, err := store.WalletChainTransactionsByIDs(ctx, userID+1, []string{"77"}); err != nil || len(other) != 0 {
		t.Fatalf("cross-user = %+v err=%v", other, err)
	}
}
