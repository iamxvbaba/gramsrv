package nameauction

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/xssnick/tonutils-go/tvm/cell"

	"telesrv/internal/domain"
	"telesrv/internal/store/memory"
	"telesrv/internal/ton"
	"telesrv/internal/ton/offline"
)

// offlineSender submits auction bodies straight into the simulator through its
// public seam, standing in for the custody-wallet send path.
type offlineSender struct {
	chain *offline.Chain
	owner string
}

func (s *offlineSender) SendAuctionBody(_ context.Context, _ string, _ int64, body *cell.Cell) error {
	return s.chain.ApplyAuctionV2(s.owner, body)
}

func TestEscrowOpenMirrorAndSettle(t *testing.T) {
	contract := addr(9)
	owner := addr(1)
	bidder := addr(2)
	now := time.Unix(1_700_000_000, 0).UTC()

	chain := offline.New(ton.NetworkMainnet)
	chain.SetAuctionAddress(contract)
	chain.SetClock(func() time.Time { return now })

	escrow := NewEscrow(chain, &offlineSender{chain: chain, owner: owner}, owner, 0)
	assigner := &recordingAssigner{}
	svc := NewService(WithStore(memory.NewNameAuctionStore()), WithEscrow(escrow), WithAssigner(assigner))
	svc.now = func() time.Time { return now }

	auction, err := svc.Open(context.Background(), OpenRequest{
		Name: "durov", Kind: KindUsername, MinBidNanoton: 1_000_000_000, OwnerAddress: owner, Duration: time.Hour,
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	onchain, ok, err := chain.AuctionV2ByHash(context.Background(), "durov")
	if err != nil || !ok {
		t.Fatalf("on-chain open missing: ok=%v err=%v", ok, err)
	}
	if onchain.MinBid != 1_000_000_000 || onchain.Owner != owner {
		t.Fatalf("on-chain open = %+v", onchain)
	}

	// A bidder escrows directly on chain.
	bidBody, err := ton.BuildAuctionBidBody(7, ton.AuctionNameHash("durov"), 2_000_000_000)
	if err != nil {
		t.Fatal(err)
	}
	if err := chain.ApplyAuctionV2(bidder, bidBody); err != nil {
		t.Fatalf("apply bid: %v", err)
	}

	// Reconcile mirrors the on-chain bid into the store.
	mirrored, err := svc.Reconcile(context.Background(), auction.ID)
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if mirrored.HighestBid != 2_000_000_000 || mirrored.HighestBidder != bidder {
		t.Fatalf("mirrored = %+v", mirrored)
	}
	// Reconcile again is idempotent: no duplicate bid row.
	if _, err := svc.Reconcile(context.Background(), auction.ID); err != nil {
		t.Fatalf("second reconcile: %v", err)
	}
	bids, err := svc.Bids(context.Background(), auction.ID, 10)
	if err != nil || len(bids) != 1 {
		t.Fatalf("bids = %+v err=%v, want a single mirrored bid", bids, err)
	}

	// Settle after the end time releases the escrow and assigns the name.
	now = now.Add(2 * time.Hour)
	settled, err := svc.Settle(context.Background(), auction.ID)
	if err != nil {
		t.Fatalf("settle: %v", err)
	}
	if !settled.Settled || settled.OwnerAddress != bidder {
		t.Fatalf("settled = %+v", settled)
	}
	if assigner.calls != 1 || assigner.name != "durov" || assigner.winner != bidder {
		t.Fatalf("assigner = %+v", assigner)
	}
	onchain, ok, _ = chain.AuctionV2ByHash(context.Background(), "durov")
	if !ok || !onchain.Settled || onchain.Owner != bidder {
		t.Fatalf("on-chain settle = %+v ok=%v", onchain, ok)
	}
}

func TestReconcileOpensUnmanagedAuction(t *testing.T) {
	contract := addr(9)
	owner := addr(1)
	now := time.Unix(1_700_000_000, 0).UTC()

	chain := offline.New(ton.NetworkMainnet)
	chain.SetAuctionAddress(contract)
	chain.SetClock(func() time.Time { return now })

	// The store row is created before the escrow is wired: Reconcile should open
	// it on chain.
	store := memory.NewNameAuctionStore()
	auction, err := store.CreateNameAuction(context.Background(), domain.NameAuctionCreateRequest{
		Kind: KindUsername, Name: "durov", MinBidNanoton: 100, EndsAt: now.Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	escrow := NewEscrow(chain, &offlineSender{chain: chain, owner: owner}, owner, 0)
	svc := NewService(WithStore(store), WithEscrow(escrow))
	svc.now = func() time.Time { return now }

	if _, err := svc.Reconcile(context.Background(), auction.ID); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if _, ok, _ := chain.AuctionV2ByHash(context.Background(), "durov"); !ok {
		t.Fatal("reconcile did not open the auction on chain")
	}
}

func TestEscrowUnconfiguredIsBookkeepingOnly(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	svc := NewService(WithStore(memory.NewNameAuctionStore()), WithEscrow(NewEscrow(nil, nil, "", 0)))
	svc.now = func() time.Time { return now }
	if _, err := svc.Open(context.Background(), OpenRequest{Name: "durov", Kind: KindUsername, MinBidNanoton: 1, Duration: time.Hour}); err != nil {
		t.Fatalf("open: %v", err)
	}
}

type fakeUsernameRegistry struct {
	req   domain.TransferCollectibleUsernameRequest
	calls int
}

func (f *fakeUsernameRegistry) Transfer(_ context.Context, req domain.TransferCollectibleUsernameRequest) (domain.CollectibleUsername, bool, error) {
	f.calls++
	f.req = req
	return domain.CollectibleUsername{}, true, nil
}

type fakePhoneRegistry struct {
	req   domain.TransferCollectiblePhoneRequest
	calls int
}

func (f *fakePhoneRegistry) TransferCollectiblePhone(_ context.Context, req domain.TransferCollectiblePhoneRequest) (domain.CollectiblePhone, bool, error) {
	f.calls++
	f.req = req
	return domain.CollectiblePhone{}, true, nil
}

func TestRegistryAssignerMovesToWinner(t *testing.T) {
	usernames := &fakeUsernameRegistry{}
	phones := &fakePhoneRegistry{}
	resolve := func(_ context.Context, address string) (int64, bool, error) {
		if address == addr(2) {
			return 77, true, nil
		}
		return 0, false, nil
	}
	assigner := NewRegistryAssigner(resolve, usernames, phones, "name-auction")

	if err := assigner.AssignName(context.Background(), domain.NameAuction{
		ID: 5, Kind: domain.NameAuctionKindUsername, Name: "durov", HighestBidder: addr(2),
	}); err != nil {
		t.Fatalf("assign username: %v", err)
	}
	if usernames.calls != 1 || usernames.req.To.ID != 77 || usernames.req.Username != "durov" || usernames.req.CommandKey != "nameauction:5" {
		t.Fatalf("username transfer = %+v", usernames.req)
	}

	if err := assigner.AssignName(context.Background(), domain.NameAuction{
		ID: 6, Kind: domain.NameAuctionKindPhone, Name: "+88812345678", HighestBidder: addr(2),
	}); err != nil {
		t.Fatalf("assign phone: %v", err)
	}
	if phones.calls != 1 || phones.req.ToUserID != 77 || phones.req.Phone != "+88812345678" || phones.req.CommandKey != "nameauction:6" {
		t.Fatalf("phone transfer = %+v", phones.req)
	}

	if err := assigner.AssignName(context.Background(), domain.NameAuction{
		ID: 7, Kind: domain.NameAuctionKindUsername, Name: "durov", HighestBidder: addr(3),
	}); !errors.Is(err, ErrWinnerUnbound) {
		t.Fatalf("unbound winner err = %v, want ErrWinnerUnbound", err)
	}
}
