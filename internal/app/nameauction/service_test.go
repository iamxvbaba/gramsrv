package nameauction

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/xssnick/tonutils-go/address"

	"telesrv/internal/ton"
	"telesrv/internal/ton/offline"
)

type recordingAssigner struct {
	name   string
	winner string
	calls  int
	err    error
}

func (a *recordingAssigner) AssignName(_ context.Context, name, winner string) error {
	a.calls++
	a.name, a.winner = name, winner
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
	chain := offline.New(ton.NetworkMainnet)
	assigner := &recordingAssigner{}
	svc := NewService(chain, WithAssigner(assigner))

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
	// Not yet ended.
	if _, err := svc.Settle(context.Background(), auction.ID); !errors.Is(err, ton.ErrAuctionClosed) {
		t.Fatalf("early settle err = %v", err)
	}
	// Force the end time by settling with a later clock.
	svc.now = func() time.Time { return time.Now().Add(2 * time.Hour) }
	settled, err := svc.Settle(context.Background(), auction.ID)
	if err != nil {
		t.Fatalf("Settle: %v", err)
	}
	if settled.Owner != addr(2) || assigner.calls != 1 || assigner.name != "durov" || assigner.winner != addr(2) {
		t.Fatalf("settled=%+v assigner=%+v", settled, assigner)
	}
}

func TestNameAuctionPhoneAndValidation(t *testing.T) {
	svc := NewService(offline.New(ton.NetworkMainnet))
	if _, err := svc.Open(context.Background(), OpenRequest{Name: "+888 1234 5678", Kind: KindPhone, MinBidNanoton: 5}); err != nil {
		t.Fatalf("phone open: %v", err)
	}
	for _, tc := range []OpenRequest{
		{Name: "ab", Kind: KindUsername},
		{Name: "12345", Kind: KindPhone},
		{Name: "durov", Kind: "channel"},
		{Name: "durov", Kind: KindUsername, MinBidNanoton: -1},
	} {
		if _, err := svc.Open(context.Background(), tc); !errors.Is(err, ErrNameAuctionInvalid) {
			t.Fatalf("open %+v err = %v, want invalid", tc, err)
		}
	}
}
