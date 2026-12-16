package postgres

import (
	"context"
	"testing"
	"time"

	"telesrv/internal/domain"
)

func TestStarGiftLedgerTransactionDirectionsPostgres(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	ownerID := (time.Now().UnixNano() & 0x1fffffffffffffff) + 3_000_000_000
	channelID := ownerID + 1
	lifecycle := NewStarGiftLifecycleStore(pool, nil, 0)

	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM ton_transactions WHERE user_id=$1`, ownerID)
		_, _ = pool.Exec(ctx, `DELETE FROM ton_balances WHERE user_id=$1`, ownerID)
		_, _ = pool.Exec(ctx, `DELETE FROM channel_stars_transactions WHERE channel_id=$1`, channelID)
		_, _ = pool.Exec(ctx, `DELETE FROM channel_stars_balances WHERE channel_id=$1`, channelID)
		_, _ = pool.Exec(ctx, `DELETE FROM channel_ton_transactions WHERE channel_id=$1`, channelID)
		_, _ = pool.Exec(ctx, `DELETE FROM channel_ton_balances WHERE channel_id=$1`, channelID)
	})

	if _, err := pool.Exec(ctx, `INSERT INTO ton_balances(user_id,balance_nanoton,granted) VALUES($1,70,true)`, ownerID); err != nil {
		t.Fatalf("insert ton balance: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO channel_stars_balances(channel_id,balance) VALUES($1,70)`, channelID); err != nil {
		t.Fatalf("insert channel stars balance: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO channel_ton_balances(channel_id,balance_nanoton) VALUES($1,70)`, channelID); err != nil {
		t.Fatalf("insert channel ton balance: %v", err)
	}
	tonIDs := make([]int64, 0, 4)
	channelStarsIDs := make([]int64, 0, 4)
	channelTonIDs := make([]int64, 0, 4)
	for i, amount := range []int64{100, -40, 20, -10} {
		date := 1_800_000_000 + i
		var tonID, channelStarsID, channelTonID int64
		if err := pool.QueryRow(ctx, `INSERT INTO ton_transactions(user_id,amount_nanoton,reason,date) VALUES($1,$2,'adjust',$3) RETURNING id`, ownerID, amount, date).Scan(&tonID); err != nil {
			t.Fatalf("insert ton transaction %d: %v", i, err)
		}
		if err := pool.QueryRow(ctx, `INSERT INTO channel_stars_transactions(channel_id,actor_user_id,amount,reason,date) VALUES($1,$2,$3,'adjust',$4) RETURNING id`, channelID, ownerID, amount, date).Scan(&channelStarsID); err != nil {
			t.Fatalf("insert channel stars transaction %d: %v", i, err)
		}
		if err := pool.QueryRow(ctx, `INSERT INTO channel_ton_transactions(channel_id,actor_user_id,amount_nanoton,reason,date) VALUES($1,$2,$3,'adjust',$4) RETURNING id`, channelID, ownerID, amount, date).Scan(&channelTonID); err != nil {
			t.Fatalf("insert channel ton transaction %d: %v", i, err)
		}
		tonIDs = append(tonIDs, tonID)
		channelStarsIDs = append(channelStarsIDs, channelStarsID)
		channelTonIDs = append(channelTonIDs, channelTonID)
	}

	tonIncoming, err := lifecycle.TonTransactions(ctx, ownerID, domain.StarsTransactionQuery{
		Limit: 10, Direction: domain.StarsTransactionDirectionIncoming,
	})
	if err != nil {
		t.Fatalf("personal ton incoming: %v", err)
	}
	assertTonTransactionAmounts(t, tonIncoming.Transactions, []int64{20, 100})

	tonOutgoing, err := lifecycle.TonTransactions(ctx, ownerID, domain.StarsTransactionQuery{
		Limit: 10, Direction: domain.StarsTransactionDirectionOutgoing, Ascending: true,
	})
	if err != nil {
		t.Fatalf("personal ton outgoing: %v", err)
	}
	assertTonTransactionAmounts(t, tonOutgoing.Transactions, []int64{-40, -10})

	channelIncoming1, err := lifecycle.ChannelStarsTransactions(ctx, channelID, domain.StarsTransactionQuery{
		Limit: 1, Direction: domain.StarsTransactionDirectionIncoming,
	})
	if err != nil {
		t.Fatalf("channel stars incoming page1: %v", err)
	}
	assertPostgresStarsAmounts(t, channelIncoming1.Transactions, []int64{20})
	if channelIncoming1.NextOffset == "" {
		t.Fatal("channel stars incoming page1 missing next offset")
	}
	channelIncoming2, err := lifecycle.ChannelStarsTransactions(ctx, channelID, domain.StarsTransactionQuery{
		Offset: channelIncoming1.NextOffset, Limit: 1, Direction: domain.StarsTransactionDirectionIncoming,
	})
	if err != nil {
		t.Fatalf("channel stars incoming page2: %v", err)
	}
	assertPostgresStarsAmounts(t, channelIncoming2.Transactions, []int64{100})
	if channelIncoming2.NextOffset != "" {
		t.Fatalf("channel stars terminal next offset = %q", channelIncoming2.NextOffset)
	}

	channelTonOutgoing, err := lifecycle.ChannelTonTransactions(ctx, channelID, domain.StarsTransactionQuery{
		Limit: 10, Direction: domain.StarsTransactionDirectionOutgoing,
	})
	if err != nil {
		t.Fatalf("channel ton outgoing: %v", err)
	}
	assertTonTransactionAmounts(t, channelTonOutgoing.Transactions, []int64{-10, -40})

	tonByID, err := lifecycle.TonTransactionsByIDs(ctx, ownerID, []int64{tonIDs[2], tonIDs[0], 999999999})
	if err != nil {
		t.Fatalf("personal ton by id: %v", err)
	}
	assertTonTransactionIDsAndAmounts(t, tonByID, []int64{tonIDs[2], tonIDs[0]}, []int64{20, 100})

	channelStarsByID, err := lifecycle.ChannelStarsTransactionsByIDs(ctx, channelID, []int64{channelStarsIDs[1], channelStarsIDs[3]})
	if err != nil {
		t.Fatalf("channel stars by id: %v", err)
	}
	if len(channelStarsByID) != 2 || channelStarsByID[0].ID != channelStarsIDs[1] || channelStarsByID[0].Amount != -40 ||
		channelStarsByID[1].ID != channelStarsIDs[3] || channelStarsByID[1].Amount != -10 {
		t.Fatalf("channel stars by id = %+v, want order/amounts for entries 1 and 3", channelStarsByID)
	}

	channelTonByID, err := lifecycle.ChannelTonTransactionsByIDs(ctx, channelID, []int64{channelTonIDs[2], channelTonIDs[0]})
	if err != nil {
		t.Fatalf("channel ton by id: %v", err)
	}
	assertTonTransactionIDsAndAmounts(t, channelTonByID, []int64{channelTonIDs[2], channelTonIDs[0]}, []int64{20, 100})
}

func assertTonTransactionIDsAndAmounts(t *testing.T, transactions []domain.TonTransaction, wantIDs, wantAmounts []int64) {
	t.Helper()
	if len(transactions) != len(wantIDs) || len(wantIDs) != len(wantAmounts) {
		t.Fatalf("ton lookup count = %d, want %d", len(transactions), len(wantIDs))
	}
	for i := range transactions {
		if transactions[i].ID != wantIDs[i] || transactions[i].Amount != wantAmounts[i] {
			t.Fatalf("ton lookup[%d] = id %d amount %d, want id %d amount %d",
				i, transactions[i].ID, transactions[i].Amount, wantIDs[i], wantAmounts[i])
		}
	}
}

func assertPostgresStarsAmounts(t *testing.T, transactions []domain.StarsTransaction, want []int64) {
	t.Helper()
	if len(transactions) != len(want) {
		t.Fatalf("stars transaction count = %d, want %d: %+v", len(transactions), len(want), transactions)
	}
	for i, amount := range want {
		if transactions[i].Amount != amount {
			t.Fatalf("stars transaction[%d].amount = %d, want %d", i, transactions[i].Amount, amount)
		}
	}
}

func assertTonTransactionAmounts(t *testing.T, transactions []domain.TonTransaction, want []int64) {
	t.Helper()
	if len(transactions) != len(want) {
		t.Fatalf("ton transaction count = %d, want %d: %+v", len(transactions), len(want), transactions)
	}
	for i, amount := range want {
		if transactions[i].Amount != amount {
			t.Fatalf("ton transaction[%d].amount = %d, want %d", i, transactions[i].Amount, amount)
		}
	}
}
