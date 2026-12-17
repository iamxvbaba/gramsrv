package postgres

import (
	"context"
	"testing"

	"telesrv/internal/domain"
)

func TestDonationStoreTokenIdentityPostgres(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	store := NewDonationStore(pool)
	txHash := "0xtokens" + randomSuffix(t)
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, "DELETE FROM donation_deposits WHERE chain_key = 'sepolia' AND tx_hash = $1", txHash)
	})
	for _, symbol := range []string{"USDT", "USDC"} {
		deposit, created, err := store.RecordDonationDeposit(ctx, domain.DonationDeposit{
			UserID: 424243, ChainKey: "sepolia", TokenSymbol: symbol, TxHash: txHash, LogIndex: 0,
			BlockNumber: 20, AmountRaw: "100", Status: domain.DonationDepositPending,
		})
		if err != nil || !created || deposit.TokenSymbol != symbol {
			t.Fatalf("record %s deposit = %+v created=%v err=%v", symbol, deposit, created, err)
		}
	}
	confirmed, err := store.UpdateDonationDepositConfirmations(ctx, "sepolia", txHash, "USDT", 0, 10)
	if err != nil || confirmed.Status != domain.DonationDepositConfirmed || confirmed.TokenSymbol != "USDT" {
		t.Fatalf("confirm USDT = %+v err=%v", confirmed, err)
	}
	pending, err := store.PendingDonationDeposits(ctx, "sepolia")
	if err != nil {
		t.Fatalf("pending deposits: %v", err)
	}
	usdcPending := false
	for _, d := range pending {
		if d.TxHash == txHash && d.TokenSymbol == "USDC" {
			usdcPending = true
		}
	}
	if !usdcPending {
		t.Fatalf("USDC deposit changed when confirming USDT; pending=%+v", pending)
	}
}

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
	confirmed, err := store.UpdateDonationDepositConfirmations(ctx, "sepolia", txHash, "", -1, 10)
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
	// A re-detected canonical transfer revives the orphaned row to pending so
	// the normal verification/confirmation path can credit it again.
	revived, created, err := store.RecordDonationDeposit(ctx, domain.DonationDeposit{
		UserID: 424242, ChainKey: "sepolia", TxHash: txHash, LogIndex: -1,
		BlockNumber: 11, AmountRaw: "100", Status: domain.DonationDepositPending,
	})
	if err != nil || created || revived.ID != deposit.ID || revived.Status != domain.DonationDepositPending ||
		revived.BlockNumber != 11 || revived.Confirmations != 0 {
		t.Fatalf("revive deposit = %+v created=%v err=%v, want existing pending at block 11", revived, created, err)
	}
	if err := pool.QueryRow(ctx, "SELECT status FROM donation_deposits WHERE id = $1", deposit.ID).Scan(&status); err != nil || status != string(domain.DonationDepositPending) {
		t.Fatalf("revived deposit status = %q err=%v, want pending", status, err)
	}
	confirmed, err = store.UpdateDonationDepositConfirmations(ctx, "sepolia", txHash, "", -1, 10)
	if err != nil || confirmed.Status != domain.DonationDepositConfirmed {
		t.Fatalf("confirm revived deposit = %+v err=%v", confirmed, err)
	}
}
