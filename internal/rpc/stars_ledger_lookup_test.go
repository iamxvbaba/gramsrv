package rpc

import (
	"context"
	"strconv"
	"testing"

	"github.com/iamxvbaba/td/clock"
	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tgerr"
	"go.uber.org/zap/zaptest"

	appchannels "telesrv/internal/app/channels"
	appstars "telesrv/internal/app/stars"
	appusers "telesrv/internal/app/users"
	"telesrv/internal/domain"
	"telesrv/internal/store/memory"
)

type ledgerLookupGifts struct {
	GiftsService
	channelStarsBalance int64
	channelTonBalance   int64
	userTonBalance      int64
	channelStars        []domain.StarsTransaction
	channelTon          []domain.TonTransaction
	userTon             []domain.TonTransaction
}

func (s *ledgerLookupGifts) ChannelStarsBalance(context.Context, int64) (int64, error) {
	return s.channelStarsBalance, nil
}

func (s *ledgerLookupGifts) ChannelStarsTransactions(context.Context, int64, domain.StarsTransactionQuery) (domain.StarsTransactionPage, error) {
	return domain.StarsTransactionPage{}, nil
}

func (s *ledgerLookupGifts) ChannelStarsTransactionsByIDs(_ context.Context, _ int64, ids []int64) ([]domain.StarsTransaction, error) {
	byID := make(map[int64]domain.StarsTransaction, len(s.channelStars))
	for _, txn := range s.channelStars {
		byID[txn.ID] = txn
	}
	return starsInRequestOrder(ids, byID), nil
}

func (s *ledgerLookupGifts) ChannelTonBalance(context.Context, int64) (int64, error) {
	return s.channelTonBalance, nil
}

func (s *ledgerLookupGifts) ChannelTonTransactions(context.Context, int64, domain.StarsTransactionQuery) (domain.TonTransactionPage, error) {
	return domain.TonTransactionPage{}, nil
}

func (s *ledgerLookupGifts) ChannelTonTransactionsByIDs(_ context.Context, _ int64, ids []int64) ([]domain.TonTransaction, error) {
	byID := make(map[int64]domain.TonTransaction, len(s.channelTon))
	for _, txn := range s.channelTon {
		byID[txn.ID] = txn
	}
	return tonInRequestOrder(ids, byID), nil
}

func (s *ledgerLookupGifts) TonBalance(context.Context, int64) (int64, error) {
	return s.userTonBalance, nil
}

func (s *ledgerLookupGifts) TonTransactionsByIDs(_ context.Context, _ int64, ids []int64) ([]domain.TonTransaction, error) {
	byID := make(map[int64]domain.TonTransaction, len(s.userTon))
	for _, txn := range s.userTon {
		byID[txn.ID] = txn
	}
	return tonInRequestOrder(ids, byID), nil
}

func starsInRequestOrder(ids []int64, byID map[int64]domain.StarsTransaction) []domain.StarsTransaction {
	out := make([]domain.StarsTransaction, 0, len(ids))
	for _, id := range ids {
		if txn, ok := byID[id]; ok {
			out = append(out, txn)
		}
	}
	return out
}

func tonInRequestOrder(ids []int64, byID map[int64]domain.TonTransaction) []domain.TonTransaction {
	out := make([]domain.TonTransaction, 0, len(ids))
	for _, id := range ids {
		if txn, ok := byID[id]; ok {
			out = append(out, txn)
		}
	}
	return out
}

func starInputIDs(ids ...int64) []tg.InputStarsTransaction {
	out := make([]tg.InputStarsTransaction, 0, len(ids))
	for _, id := range ids {
		out = append(out, tg.InputStarsTransaction{ID: strconv.FormatInt(id, 10)})
	}
	return out
}

func TestPaymentsGetStarsTransactionsByIDPersonal(t *testing.T) {
	ctx := context.Background()
	userStore := memory.NewUserStore()
	alice, _ := userStore.Create(ctx, domain.User{AccessHash: 101, Phone: "15550008101", FirstName: "Alice"})
	bob, _ := userStore.Create(ctx, domain.User{AccessHash: 102, Phone: "15550008102", FirstName: "Bob"})
	starsStore := memory.NewStarsStore()
	starsSvc := appstars.NewService(starsStore, appstars.WithStartingGrant(100))
	r := New(Config{}, Deps{
		Users: appusers.NewService(userStore),
		Stars: starsSvc,
	}, zaptest.NewLogger(t), clock.System)
	aliceCtx := WithUserID(ctx, alice.ID)

	if _, err := starsSvc.GetBalance(ctx, alice.ID); err != nil {
		t.Fatalf("seed grant: %v", err)
	}
	if _, err := starsSvc.Debit(ctx, alice.ID, 25, domain.StarsReasonPaidMessage,
		domain.Peer{Type: domain.PeerTypeUser, ID: bob.ID}, "Paid message", ""); err != nil {
		t.Fatalf("seed debit: %v", err)
	}

	req := &tg.PaymentsGetStarsTransactionsByIDRequest{
		Peer: &tg.InputPeerSelf{},
		ID:   starInputIDs(2, 1),
	}
	got, err := r.onPaymentsGetStarsTransactionsByID(aliceCtx, req)
	if err != nil {
		t.Fatalf("getStarsTransactionsByID: %v", err)
	}
	if balance, ok := got.Balance.(*tg.StarsAmount); !ok || balance.Amount != 75 {
		t.Fatalf("balance = %+v, want 75", got.Balance)
	}
	history, ok := got.GetHistory()
	if !ok || len(history) != 2 {
		t.Fatalf("history = %+v ok=%v, want 2", history, ok)
	}
	if history[0].ID != "2" || history[1].ID != "1" {
		t.Fatalf("history order = %q/%q, want 2/1", history[0].ID, history[1].ID)
	}
	if amount, ok := history[0].Amount.(*tg.StarsAmount); !ok || amount.Amount != -25 {
		t.Fatalf("history[0] = %+v, want paid -25", history[0])
	}
	if paidMessages, ok := history[0].GetPaidMessages(); !ok || paidMessages != 1 {
		t.Fatalf("history[0] paid_messages = %d/%v, want 1/true", paidMessages, ok)
	}
	if amount, ok := history[1].Amount.(*tg.StarsAmount); !ok || amount.Amount != 100 {
		t.Fatalf("history[1] = %+v, want grant 100", history[1])
	}
	if len(got.Users) == 0 {
		t.Fatal("history counterparty user was not hydrated")
	}

	// An empty id list still returns the authoritative balance envelope.
	empty, err := r.onPaymentsGetStarsTransactionsByID(aliceCtx, &tg.PaymentsGetStarsTransactionsByIDRequest{
		Peer: &tg.InputPeerSelf{},
	})
	if err != nil {
		t.Fatalf("empty getStarsTransactionsByID: %v", err)
	}
	if _, ok := empty.GetHistory(); ok {
		t.Fatalf("empty lookup history = %+v, want absent", empty.History)
	}

	for _, tc := range []struct {
		name string
		ids  []tg.InputStarsTransaction
		want string
	}{
		{name: "missing id", ids: starInputIDs(999), want: "TRANSACTION_ID_INVALID"},
		{name: "malformed id", ids: []tg.InputStarsTransaction{{ID: "abc"}}, want: "TRANSACTION_ID_INVALID"},
		{name: "zero id", ids: starInputIDs(0), want: "TRANSACTION_ID_INVALID"},
		{name: "refund lookup", ids: []tg.InputStarsTransaction{{ID: "1", Refund: true}}, want: "TRANSACTION_ID_INVALID"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := r.onPaymentsGetStarsTransactionsByID(aliceCtx, &tg.PaymentsGetStarsTransactionsByIDRequest{
				Peer: &tg.InputPeerSelf{},
				ID:   tc.ids,
			})
			if !tgerr.Is(err, tc.want) {
				t.Fatalf("err = %v, want %s", err, tc.want)
			}
		})
	}

	tooMany := make([]tg.InputStarsTransaction, domain.MaxStarsTransactionsByIDLimit+1)
	for i := range tooMany {
		tooMany[i].ID = strconv.Itoa(i + 1)
	}
	if _, err := r.onPaymentsGetStarsTransactionsByID(aliceCtx, &tg.PaymentsGetStarsTransactionsByIDRequest{
		Peer: &tg.InputPeerSelf{},
		ID:   tooMany,
	}); !tgerr.Is(err, "LIMIT_INVALID") {
		t.Fatalf("too many ids err = %v, want LIMIT_INVALID", err)
	}
}

func TestPaymentsGetStarsTransactionsByIDChannelAndTon(t *testing.T) {
	const viewerID, channelID int64 = 1000000001, 2000000001
	view := domain.ChannelView{
		Channel: domain.Channel{ID: channelID, AccessHash: 9876, Title: "Lookup Channel", Broadcast: true, CreatorUserID: viewerID},
		Self:    domain.ChannelMember{ChannelID: channelID, UserID: viewerID, Role: domain.ChannelRoleCreator, Status: domain.ChannelMemberActive},
	}
	gifts := &ledgerLookupGifts{
		channelStarsBalance: 70,
		channelTonBalance:   900,
		userTonBalance:      500,
		channelStars: []domain.StarsTransaction{
			{ID: 1, Amount: 10, Date: 10, Reason: domain.StarsReasonGift},
			{ID: 2, Amount: 20, Date: 20, Reason: domain.StarsReasonGift},
		},
		channelTon: []domain.TonTransaction{
			{ID: 4, Amount: 900, Date: 40, Reason: domain.StarsReasonGiftResale},
		},
		userTon: []domain.TonTransaction{
			{ID: 6, Amount: 500, Date: 60, Reason: domain.StarsReasonTopup},
		},
	}
	r := New(Config{}, Deps{Gifts: gifts, Channels: &channelLedgerChannels{view: view}}, zaptest.NewLogger(t), clock.System)
	ctx := WithUserID(context.Background(), viewerID)
	peer := &tg.InputPeerChannel{ChannelID: channelID, AccessHash: view.Channel.AccessHash}

	starsStatus, err := r.onPaymentsGetStarsTransactionsByID(ctx, &tg.PaymentsGetStarsTransactionsByIDRequest{
		Peer: peer,
		ID:   starInputIDs(2, 1),
	})
	if err != nil {
		t.Fatalf("channel stars lookup: %v", err)
	}
	if balance, ok := starsStatus.Balance.(*tg.StarsAmount); !ok || balance.Amount != 70 {
		t.Fatalf("channel stars balance = %+v, want 70", starsStatus.Balance)
	}
	starsHistory, ok := starsStatus.GetHistory()
	if !ok || len(starsHistory) != 2 || starsHistory[0].ID != "2" || starsHistory[1].ID != "1" {
		t.Fatalf("channel stars history = %+v ok=%v", starsHistory, ok)
	}

	tonReq := &tg.PaymentsGetStarsTransactionsByIDRequest{Peer: peer, ID: starInputIDs(4)}
	tonReq.SetTon(true)
	tonStatus, err := r.onPaymentsGetStarsTransactionsByID(ctx, tonReq)
	if err != nil {
		t.Fatalf("channel ton lookup: %v", err)
	}
	if balance, ok := tonStatus.Balance.(*tg.StarsTonAmount); !ok || balance.Amount != 900 {
		t.Fatalf("channel ton balance = %+v, want 900", tonStatus.Balance)
	}
	tonHistory, ok := tonStatus.GetHistory()
	if !ok || len(tonHistory) != 1 || tonHistory[0].ID != "4" {
		t.Fatalf("channel ton history = %+v ok=%v", tonHistory, ok)
	}
	if amount, ok := tonHistory[0].Amount.(*tg.StarsTonAmount); !ok || amount.Amount != 900 || !tonHistory[0].StargiftResale {
		t.Fatalf("channel ton entry = %+v", tonHistory[0])
	}

	userTonReq := &tg.PaymentsGetStarsTransactionsByIDRequest{Peer: &tg.InputPeerSelf{}, ID: starInputIDs(6)}
	userTonReq.SetTon(true)
	userTonStatus, err := r.onPaymentsGetStarsTransactionsByID(ctx, userTonReq)
	if err != nil {
		t.Fatalf("user ton lookup: %v", err)
	}
	if balance, ok := userTonStatus.Balance.(*tg.StarsTonAmount); !ok || balance.Amount != 500 {
		t.Fatalf("user ton balance = %+v, want 500", userTonStatus.Balance)
	}
	if history, ok := userTonStatus.GetHistory(); !ok || len(history) != 1 || history[0].ID != "6" {
		t.Fatalf("user ton history = %+v ok=%v", history, ok)
	}

	if _, err := r.onPaymentsGetStarsTransactionsByID(ctx, &tg.PaymentsGetStarsTransactionsByIDRequest{
		Peer: peer,
		ID:   starInputIDs(999),
	}); !tgerr.Is(err, "TRANSACTION_ID_INVALID") {
		t.Fatalf("missing channel transaction err = %v, want TRANSACTION_ID_INVALID", err)
	}
}

func (s *botWalletGifts) BotStarsTransactionsByIDs(_ context.Context, _ int64, ids []int64) ([]domain.StarsTransaction, error) {
	byID := make(map[int64]domain.StarsTransaction, len(s.page.Transactions))
	for _, txn := range s.page.Transactions {
		byID[txn.ID] = txn
	}
	return starsInRequestOrder(ids, byID), nil
}

func TestPaymentsGetStarsTransactionsByIDBotWallet(t *testing.T) {
	r, ownerID, botID := botWalletFixture(t, 750, 900)
	gifts := r.deps.Gifts.(*botWalletGifts)
	gifts.page = domain.StarsTransactionPage{
		Balance: 750,
		Transactions: []domain.StarsTransaction{
			{ID: 7, Amount: 500, Date: 1700006400, Reason: domain.StarsReasonBotInvoice},
			{ID: 8, Amount: 250, Date: 1700006500, Reason: domain.StarsReasonBotInvoice},
		},
	}
	ctx := WithUserID(context.Background(), ownerID)
	peer := &tg.InputPeerUser{UserID: botID, AccessHash: 1}
	got, err := r.onPaymentsGetStarsTransactionsByID(ctx, &tg.PaymentsGetStarsTransactionsByIDRequest{
		Peer: peer,
		ID:   starInputIDs(8, 7),
	})
	if err != nil {
		t.Fatalf("bot wallet lookup: %v", err)
	}
	if balance, ok := got.Balance.(*tg.StarsAmount); !ok || balance.Amount != 750 {
		t.Fatalf("bot wallet balance = %+v, want 750", got.Balance)
	}
	history, ok := got.GetHistory()
	if !ok || len(history) != 2 || history[0].ID != "8" || history[1].ID != "7" {
		t.Fatalf("bot wallet history = %+v ok=%v", history, ok)
	}
	if _, err := r.onPaymentsGetStarsTransactionsByID(ctx, &tg.PaymentsGetStarsTransactionsByIDRequest{
		Peer: peer,
		ID:   starInputIDs(999),
	}); !tgerr.Is(err, "TRANSACTION_ID_INVALID") {
		t.Fatalf("missing bot wallet transaction err = %v, want TRANSACTION_ID_INVALID", err)
	}
}

func TestAccountGetPaidMessagesRevenueDirectUser(t *testing.T) {
	ctx := context.Background()
	userStore := memory.NewUserStore()
	alice, _ := userStore.Create(ctx, domain.User{AccessHash: 201, Phone: "15550008201", FirstName: "Alice"})
	bob, _ := userStore.Create(ctx, domain.User{AccessHash: 202, Phone: "15550008202", FirstName: "Bob"})
	carol, _ := userStore.Create(ctx, domain.User{AccessHash: 203, Phone: "15550008203", FirstName: "Carol"})
	starsSvc := appstars.NewService(memory.NewStarsStore(), appstars.WithStartingGrant(100))
	r := New(Config{}, Deps{
		Users: appusers.NewService(userStore),
		Stars: starsSvc,
	}, zaptest.NewLogger(t), clock.System)
	bobCtx := WithUserID(ctx, bob.ID)

	if _, err := starsSvc.Credit(ctx, bob.ID, 17, domain.StarsReasonPaidMessage,
		domain.Peer{Type: domain.PeerTypeUser, ID: alice.ID}, "Paid message", ""); err != nil {
		t.Fatalf("credit alice paid message: %v", err)
	}
	if _, err := starsSvc.Credit(ctx, bob.ID, 9, domain.StarsReasonPaidMessage,
		domain.Peer{Type: domain.PeerTypeUser, ID: carol.ID}, "Paid message", ""); err != nil {
		t.Fatalf("credit carol paid message: %v", err)
	}
	if _, err := starsSvc.Credit(ctx, bob.ID, 11, domain.StarsReasonGift,
		domain.Peer{Type: domain.PeerTypeUser, ID: alice.ID}, "Gift", ""); err != nil {
		t.Fatalf("credit gift: %v", err)
	}

	aliceReq := &tg.AccountGetPaidMessagesRevenueRequest{UserID: &tg.InputUser{UserID: alice.ID, AccessHash: alice.AccessHash}}
	got, err := r.onAccountGetPaidMessagesRevenue(bobCtx, aliceReq)
	if err != nil {
		t.Fatalf("getPaidMessagesRevenue(alice): %v", err)
	}
	if got.StarsAmount != 17 {
		t.Fatalf("revenue from alice = %d, want 17", got.StarsAmount)
	}
	carolReq := &tg.AccountGetPaidMessagesRevenueRequest{UserID: &tg.InputUser{UserID: carol.ID, AccessHash: carol.AccessHash}}
	got, err = r.onAccountGetPaidMessagesRevenue(bobCtx, carolReq)
	if err != nil || got.StarsAmount != 9 {
		t.Fatalf("revenue from carol = %+v err=%v, want 9", got, err)
	}
	if _, err := r.onAccountGetPaidMessagesRevenue(bobCtx, &tg.AccountGetPaidMessagesRevenueRequest{
		UserID: &tg.InputUser{UserID: 9001, AccessHash: 1},
	}); !tgerr.Is(err, "USER_ID_INVALID") {
		t.Fatalf("unknown payer err = %v, want USER_ID_INVALID", err)
	}
}

func TestAccountGetPaidMessagesRevenueMonoforum(t *testing.T) {
	ctx := context.Background()
	userStore := memory.NewUserStore()
	owner, _ := userStore.Create(ctx, domain.User{AccessHash: 301, Phone: "15550008301", FirstName: "Owner"})
	sub, _ := userStore.Create(ctx, domain.User{AccessHash: 302, Phone: "15550008302", FirstName: "Sub"})
	channelStore := memory.NewChannelStore()
	channelSvc := appchannels.NewService(channelStore)
	starsSvc := appstars.NewService(memory.NewStarsStore(), appstars.WithStartingGrant(100))
	r := New(Config{}, Deps{
		Users:    appusers.NewService(userStore),
		Channels: channelSvc,
		Stars:    starsSvc,
	}, zaptest.NewLogger(t), clock.System)

	created, err := channelSvc.CreateChannel(ctx, owner.ID, domain.CreateChannelRequest{Title: "Paid DMs", Broadcast: true, Date: 1000})
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	enabled, err := channelStore.SetPaidMessagesPrice(ctx, owner.ID, created.Channel.ID, 7, true)
	if err != nil {
		t.Fatalf("enable paid DMs: %v", err)
	}
	monoID := enabled.Channel.LinkedMonoforumID
	mono, err := channelStore.GetChannelByID(ctx, monoID)
	if err != nil {
		t.Fatalf("get monoforum: %v", err)
	}
	if _, err := starsSvc.GetBalance(ctx, sub.ID); err != nil {
		t.Fatalf("seed subscriber grant: %v", err)
	}
	parentPeer := domain.Peer{Type: domain.PeerTypeChannel, ID: created.Channel.ID}
	for i := 0; i < 2; i++ {
		if _, err := starsSvc.Debit(ctx, sub.ID, 7, domain.StarsReasonPaidMessage, parentPeer, "Paid message", ""); err != nil {
			t.Fatalf("seed paid monoforum debit %d: %v", i, err)
		}
	}

	ownerCtx := WithUserID(ctx, owner.ID)
	req := &tg.AccountGetPaidMessagesRevenueRequest{UserID: &tg.InputUser{UserID: sub.ID, AccessHash: sub.AccessHash}}
	req.SetParentPeer(&tg.InputPeerChannel{ChannelID: created.Channel.ID, AccessHash: created.Channel.AccessHash})
	got, err := r.onAccountGetPaidMessagesRevenue(ownerCtx, req)
	if err != nil {
		t.Fatalf("monoforum revenue via parent peer: %v", err)
	}
	// Each 7-Star message credits floor(7*850/1000)=5, so two messages credit 10.
	if got.StarsAmount != 10 {
		t.Fatalf("monoforum revenue via parent = %d, want 10", got.StarsAmount)
	}
	monoReq := &tg.AccountGetPaidMessagesRevenueRequest{UserID: &tg.InputUser{UserID: sub.ID, AccessHash: sub.AccessHash}}
	monoReq.SetParentPeer(&tg.InputPeerChannel{ChannelID: mono.ID, AccessHash: mono.AccessHash})
	got, err = r.onAccountGetPaidMessagesRevenue(ownerCtx, monoReq)
	if err != nil || got.StarsAmount != 10 {
		t.Fatalf("monoforum revenue via mono = %+v err=%v, want 10", got, err)
	}
}
