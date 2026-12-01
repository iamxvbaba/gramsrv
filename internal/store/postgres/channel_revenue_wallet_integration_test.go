package postgres

import (
	"context"
	"errors"
	"testing"
	"time"

	"telesrv/internal/domain"
)

// payments.withdrawStarsRevenueToWallet: one transaction debits the channel's
// revenue and credits the creator, with no pending claim command.
func TestWithdrawChannelRevenueToWalletPostgres(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	suffix := randomSuffix(t)
	now := int(time.Now().Unix())
	users := NewUserStore(pool)
	creator := createTestUser(t, ctx, users, "+1889"+suffix+"01", "WalletCreator", "")
	created, err := NewChannelStore(pool).CreateChannel(ctx, domain.CreateChannelRequest{
		CreatorUserID: creator.ID, Title: "Wallet " + suffix, Broadcast: true, Date: now,
	})
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	channelID := created.Channel.ID
	lifecycle := NewStarGiftLifecycleStore(pool, nil, 0)
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM channel_stars_transactions WHERE channel_id=$1`, channelID)
		_, _ = pool.Exec(ctx, `DELETE FROM channel_stars_balances WHERE channel_id=$1`, channelID)
		_, _ = pool.Exec(ctx, `DELETE FROM channel_ton_transactions WHERE channel_id=$1`, channelID)
		_, _ = pool.Exec(ctx, `DELETE FROM channel_ton_balances WHERE channel_id=$1`, channelID)
		_, _ = pool.Exec(ctx, `DELETE FROM stars_transactions WHERE user_id=$1`, creator.ID)
		_, _ = pool.Exec(ctx, `DELETE FROM stars_balances WHERE user_id=$1`, creator.ID)
		_, _ = pool.Exec(ctx, `DELETE FROM ton_transactions WHERE user_id=$1`, creator.ID)
		_, _ = pool.Exec(ctx, `DELETE FROM ton_balances WHERE user_id=$1`, creator.ID)
		_, _ = pool.Exec(ctx, `DELETE FROM channels WHERE id=$1`, channelID)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, creator.ID)
	})
	if _, err := pool.Exec(ctx, `INSERT INTO channel_stars_balances(channel_id,balance) VALUES($1,100)`, channelID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO channel_ton_balances(channel_id,balance_nanoton) VALUES($1,900)`, channelID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO stars_balances(user_id,balance,granted) VALUES($1,7,true)`, creator.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO ton_balances(user_id,balance_nanoton,granted) VALUES($1,5,true)`, creator.ID); err != nil {
		t.Fatal(err)
	}

	stars, err := lifecycle.WithdrawChannelRevenueToWallet(ctx, domain.ChannelRevenueWalletWithdrawalRequest{
		ChannelID: channelID, CreatorUserID: creator.ID, Currency: domain.ChannelRevenueStars, Amount: 40, Date: now,
	})
	if err != nil || stars.Status != "completed" || stars.Amount != 40 || stars.ChannelBalanceAfter != 60 ||
		stars.UserBalanceAfter != 47 || stars.ChannelTransactionID <= 0 || stars.UserTransactionID <= 0 {
		t.Fatalf("stars wallet withdrawal = %+v err=%v", stars, err)
	}
	var noPending int
	if err := pool.QueryRow(ctx, `SELECT count(*)::int FROM channel_revenue_withdrawals WHERE channel_id=$1`, channelID).Scan(&noPending); err != nil {
		t.Fatal(err)
	}
	if noPending != 0 {
		t.Fatalf("wallet withdrawal persisted %d pending commands, want 0", noPending)
	}

	ton, err := lifecycle.WithdrawChannelRevenueToWallet(ctx, domain.ChannelRevenueWalletWithdrawalRequest{
		ChannelID: channelID, CreatorUserID: creator.ID, Currency: domain.ChannelRevenueTON, Amount: 0, Date: now + 1,
	})
	if err != nil || ton.Amount != 900 || ton.ChannelBalanceAfter != 0 || ton.UserBalanceAfter != 905 {
		t.Fatalf("ton wallet withdrawal (whole balance) = %+v err=%v", ton, err)
	}

	if _, err := lifecycle.WithdrawChannelRevenueToWallet(ctx, domain.ChannelRevenueWalletWithdrawalRequest{
		ChannelID: channelID, CreatorUserID: creator.ID, Currency: domain.ChannelRevenueStars, Amount: 999, Date: now + 2,
	}); !errors.Is(err, domain.ErrChannelRevenueInsufficient) {
		t.Fatalf("over-balance withdrawal err=%v, want ErrChannelRevenueInsufficient", err)
	}
}
