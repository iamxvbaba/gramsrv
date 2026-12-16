package postgres

import (
	"context"
	"testing"

	"telesrv/internal/domain"
)

func TestDonationStoreOrphanDepositPostgres(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	store := NewDonationStore(pool)
	txHash := "0xorphan" + randomSuffix(t)
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, "DELETE FROM donation_deposits WHERE chain_key = 'sepolia' AND tx_hash = $1", txHash)
	})
	deposit, created, err := store.RecordDonationDeposit(ctx, domain.DonationDeposit{
		UserID: 424242, ChainKey: "sepolia", TxHash: txHash, LogIndex: -1,
		BlockNumber: 10, AmountRaw: "100", Status: domain.DonationDepositPending,
	})
	if err != nil || !created || deposit.Status != domain.DonationDepositPending {
		t.Fatalf("record deposit = %+v created=%v err=%v", deposit, created, err)
	}
	confirmed, err := store.UpdateDonationDepositConfirmations(ctx, "sepolia", txHash, -1, 10)
	if err != nil || confirmed.Status != domain.DonationDepositConfirmed {
		t.Fatalf("confirm deposit = %+v err=%v", confirmed, err)
	}
	orphaned, err := store.OrphanDonationDeposit(ctx, deposit.ID)
	if err != nil || !orphaned {
		t.Fatalf("orphan deposit = %v err=%v, want true", orphaned, err)
	}
	again, err := store.OrphanDonationDeposit(ctx, deposit.ID)
	if err != nil || again {
		t.Fatalf("orphan deposit again = %v err=%v, want false", again, err)
	}
	_, credited, err := store.CreditDonationDeposit(ctx, deposit.ID, 1, 1, 1)
	if err != nil || credited {
		t.Fatalf("credit orphaned deposit credited=%v err=%v, want false", credited, err)
	}
	var status string
	if err := pool.QueryRow(ctx, "SELECT status FROM donation_deposits WHERE id = $1", deposit.ID).Scan(&status); err != nil || status != string(domain.DonationDepositOrphaned) {
		t.Fatalf("deposit status = %q err=%v, want orphaned", status, err)
	}
}
