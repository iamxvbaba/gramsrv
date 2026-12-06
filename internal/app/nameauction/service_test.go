package nameauction

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/xssnick/tonutils-go/address"

	"telesrv/internal/domain"
	"telesrv/internal/store/memory"
)

type recordingAssigner struct {
	name   string
	winner string
	calls  int
	err    error
}

func (a *recordingAssigner) AssignName(_ context.Context, auction domain.NameAuction) error {
	a.calls++
	a.name, a.winner = auction.Name, auction.HighestBidder
	return a.err
}

func addr(seed byte) string {
	hash := make([]byte, 32)
	for i := range hash {
		hash[i] = seed + byte(i)
	}
	return address.NewAddress(0, 0, hash).String()
}

func TestNameAuctionUsernameSettlement(t *testing.T) {
	assigner := &recordingAssigner{}
	svc := NewService(WithStore(memory.NewNameAuctionStore()), WithAssigner(assigner))
	now := time.Now()
	svc.now = func() time.Time { return now }

	auction, err := svc.Open(context.Background(), OpenRequest{
		Name: "Durov", Kind: KindUsername, MinBidNanoton: 1_000_000_000, OwnerAddress: addr(1), Duration: time.Hour,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if auction.Name != "durov" {
		t.Fatalf("name = %q, want durov", auction.Name)
	}
	if _, err := svc.Bid(context.Background(), auction.ID, addr(2), 2_000_000_000); err != nil {
		t.Fatalf("Bid: %v", err)
	}
	if assigner.calls != 0 {
		t.Fatal("assigner ran before settlement")
	}
	if _, err := svc.Settle(context.Background(), auction.ID); !errors.Is(err, domain.ErrNameAuctionClosed) {
		t.Fatalf("early settle err = %v", err)
	}
	now = now.Add(2 * time.Hour)
	settled, err := svc.Settle(context.Background(), auction.ID)
	if err != nil {
		t.Fatalf("Settle: %v", err)
	}
	if settled.OwnerAddress != addr(2) || assigner.calls != 1 || assigner.name != "durov" || assigner.winner != addr(2) {
		t.Fatalf("settled=%+v assigner=%+v", settled, assigner)
	}
}

func TestNameAuctionBidRules(t *testing.T) {
	svc := NewService(WithStore(memory.NewNameAuctionStore()))
	now := time.Now()
	svc.now = func() time.Time { return now }
	auction, _ := svc.Open(context.Background(), OpenRequest{Name: "durov", Kind: KindUsername, MinBidNanoton: 100, Duration: time.Hour})
	if _, err := svc.Bid(context.Background(), auction.ID, addr(2), 50); !errors.Is(err, domain.ErrNameAuctionBidTooLow) {
		t.Fatalf("low bid err = %v", err)
	}
	if _, err := svc.Bid(context.Background(), auction.ID, addr(2), 150); err != nil {
		t.Fatalf("bid: %v", err)
	}
	if _, err := svc.Bid(context.Background(), auction.ID, addr(3), 150); !errors.Is(err, domain.ErrNameAuctionBidTooLow) {
		t.Fatalf("tie bid err = %v", err)
	}
	bids, err := svc.Bids(context.Background(), auction.ID, 10)
	if err != nil || len(bids) != 1 || bids[0].AmountNanoton != 150 {
		t.Fatalf("bids = %+v err = %v", bids, err)
	}
	if _, err := svc.Open(context.Background(), OpenRequest{Name: "durov", Kind: KindUsername, MinBidNanoton: 100, Duration: time.Hour}); !errors.Is(err, domain.ErrNameAuctionAlreadyOpen) {
		t.Fatalf("second open err = %v", err)
	}
}

func TestNameAuctionPhoneAndValidation(t *testing.T) {
	svc := NewService(WithStore(memory.NewNameAuctionStore()))
	if _, err := svc.Open(context.Background(), OpenRequest{Name: "+888 1234 5678", Kind: KindPhone, MinBidNanoton: 5}); err != nil {
		t.Fatalf("phone open: %v", err)
	}
	for _, tc := range []OpenRequest{
		{Name: "ab", Kind: KindUsername},
		{Name: "12345", Kind: KindPhone},
		{Name: "durov", Kind: "channel"},
		{Name: "durov", Kind: KindUsername, MinBidNanoton: -1},
	} {
		if _, err := svc.Open(context.Background(), tc); !errors.Is(err, domain.ErrNameAuctionInvalid) {
			t.Fatalf("open %+v err = %v, want invalid", tc, err)
		}
	}
	if _, err := svc.List(context.Background(), KindPhone, 10); err != nil {
		t.Fatalf("list: %v", err)
	}
}
