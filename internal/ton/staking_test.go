package ton

import (
	"context"
	"errors"
	"math/big"
	"testing"

	"github.com/xssnick/tonutils-go/address"
)

func TestClientStakingPreparedAndUnavailableInfo(t *testing.T) {
	ownerAddr := address.NewAddress(0, 0, make([]byte, 32))
	poolAddr := address.NewAddress(0, 0, byteHash(0x40))
	cfg := DefaultConfig()
	cfg.StakingPoolAddress = poolAddr.String()
	client, err := NewClient(cfg)
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	defer client.Close()

	if client.StakingPoolAddress() != poolAddr.String() {
		t.Fatalf("pool address = %q", client.StakingPoolAddress())
	}

	prepared, err := client.PrepareStake(context.Background(), StakingRequest{Owner: ownerAddr.String(), QueryID: 3, Amount: 2_000_000_000})
	if err != nil {
		t.Fatalf("prepare stake: %v", err)
	}
	if prepared.Destination != poolAddr.String() || prepared.Value != 2_000_000_000 || len(prepared.Body) == 0 || prepared.Action != StakingActionDeposit {
		t.Fatalf("prepared = %+v", prepared)
	}

	// An invalid owner is rejected before any chain query; the pool read itself
	// is exercised through parseStakingInfoTuple below (no network here).
	if _, err := client.StakingInfo(context.Background(), "bogus"); !errors.Is(err, ErrStakingInputInvalid) {
		t.Fatalf("StakingInfo(bad owner) err = %v, want ErrStakingInputInvalid", err)
	}

	// Disabling the pool makes the whole family fail closed.
	client.SetStakingPoolAddress("")
	if _, err := client.PrepareStake(context.Background(), StakingRequest{Owner: ownerAddr.String(), Amount: 1}); !errors.Is(err, ErrStakingDisabled) {
		t.Fatalf("disabled prepare err = %v, want ErrStakingDisabled", err)
	}
}

func TestClientStakingRejectsBadAddress(t *testing.T) {
	cfg := DefaultConfig()
	cfg.StakingPoolAddress = "not-an-address"
	if _, err := NewClient(cfg); err == nil {
		t.Fatal("NewClient accepted an invalid staking pool address")
	}
	client, _ := NewClient(DefaultConfig())
	defer client.Close()
	if _, err := client.PrepareStake(context.Background(), StakingRequest{Owner: "bogus", Amount: 1}); !errors.Is(err, ErrStakingDisabled) {
		t.Fatalf("unconfigured prepare err = %v, want ErrStakingDisabled", err)
	}
}

func byteHash(start byte) []byte {
	out := make([]byte, 32)
	for i := range out {
		out[i] = start + byte(i)
	}
	return out
}

// TestParseStakingInfoTuple covers the get_staking_info stack mapping and its
// fail-closed cases.
func TestParseStakingInfoTuple(t *testing.T) {
	big := func(v int64) *big.Int { return big.NewInt(v) }

	info, err := parseStakingInfoTuple([]any{big(1), big(0), big(500), big(1_000_000), big(2_000_000), big(3_000_000), big(1_700_000_000)})
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if !info.Halted || info.DepositsClosed || info.Apr != 0.05 || info.Staked != 1_000_000 || info.Available != 2_000_000 || info.PendingTon != 3_000_000 || info.RoundClosesAt != 1_700_000_000 {
		t.Fatalf("info = %+v", info)
	}

	for _, tc := range []struct {
		name  string
		tuple []any
	}{
		{name: "short tuple", tuple: []any{big(0), big(0), big(0)}},
		{name: "non integer", tuple: []any{big(0), big(0), big(0), "x", big(0), big(0), big(0)}},
		{name: "negative balance", tuple: []any{big(0), big(0), big(0), big(-1), big(0), big(0), big(0)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := parseStakingInfoTuple(tc.tuple); !errors.Is(err, ErrUnavailable) {
				t.Fatalf("err = %v, want ErrUnavailable", err)
			}
		})
	}
}
