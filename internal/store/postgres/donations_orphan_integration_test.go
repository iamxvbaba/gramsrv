package postgres

import (
	"context"
	"strings"
	"testing"

	"telesrv/deploy"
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

func TestDonationDepositTokenIdentityDownRejectsDuplicateLegacyIdentityPostgres(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	txHash := "0xdup" + randomSuffix(t)
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, "DELETE FROM donation_deposits WHERE chain_key = 'sepolia' AND tx_hash = $1", txHash)
	})
	if _, err := pool.Exec(ctx, `
INSERT INTO donation_deposits
    (user_id, chain_key, token_symbol, tx_hash, log_index, block_number, amount_raw, status)
VALUES
    (424244, 'sepolia', 'USDT', $1, 0, 20, 100, 'pending'),
    (424244, 'sepolia', 'USDC', $1, 0, 20, 100, 'pending')`, txHash); err != nil {
		t.Fatalf("seed token-aware duplicate deposits: %v", err)
	}
	downSQL, err := deploy.Migrations.ReadFile("migrations/20261203040043_donation_deposit_token_identity.down.sql")
	if err != nil {
		t.Fatalf("read 043 down: %v", err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, downErr := tx.Exec(ctx, string(downSQL))
	_ = tx.Rollback(ctx)
	if downErr == nil || !strings.Contains(downErr.Error(), "cannot downgrade donation deposit token identity") {
		t.Fatalf("043 down error=%v, want duplicate financial identity guard", downErr)
	}
	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*)::int FROM donation_deposits WHERE chain_key = 'sepolia' AND tx_hash = $1`, txHash).Scan(&count); err != nil {
		t.Fatalf("count preserved deposits: %v", err)
	}
	if count != 2 {
		t.Fatalf("preserved deposits = %d, want 2 after rejected down", count)
	}
	var transferConstraint bool
	if err := pool.QueryRow(ctx, `
SELECT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'donation_deposits_transfer_uniq')`).Scan(&transferConstraint); err != nil {
		t.Fatalf("check token-aware constraint: %v", err)
	}
	if !transferConstraint {
		t.Fatal("rejected 043 down discarded the token-aware deposit constraint")
	}

	// With no duplicate legacy identities, rollback restores the old constraint.
	if _, err := pool.Exec(ctx, "DELETE FROM donation_deposits WHERE chain_key = 'sepolia' AND tx_hash = $1", txHash); err != nil {
		t.Fatalf("clean duplicate deposits: %v", err)
	}
	tx, err = pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, string(downSQL)); err != nil {
		_ = tx.Rollback(ctx)
		t.Fatalf("043 down without duplicates: %v", err)
	}
	var oldConstraint, newConstraint bool
	if err := tx.QueryRow(ctx, `
SELECT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'donation_deposits_tx_uniq'),
       EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'donation_deposits_transfer_uniq')`).Scan(&oldConstraint, &newConstraint); err != nil {
		_ = tx.Rollback(ctx)
		t.Fatalf("inspect 043 rollback constraints: %v", err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatalf("rollback 043 inspection: %v", err)
	}
	if !oldConstraint || newConstraint {
		t.Fatalf("043 rollback constraints old=%v token_aware=%v, want true/false", oldConstraint, newConstraint)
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
