package ton

import (
	"testing"
	"time"
)

func TestDefaultGasPolicyIsValid(t *testing.T) {
	if err := DefaultGasPolicy().Validate(); err != nil {
		t.Fatalf("default gas policy invalid: %v", err)
	}
}

func TestGasPolicyRejectsUnsafeValues(t *testing.T) {
	cases := map[string]func(*GasPolicy){
		"negative forward":  func(g *GasPolicy) { g.ForwardNanoton = -1 },
		"huge forward":      func(g *GasPolicy) { g.ForwardNanoton = MaxForwardNanoton + 1 },
		"carry all balance": func(g *GasPolicy) { g.SendMode = CarryAllBalanceBit | 3 },
		"expiry too short":  func(g *GasPolicy) { g.Expiry = time.Second },
		"expiry too long":   func(g *GasPolicy) { g.Expiry = time.Hour },
		"negative max fee":  func(g *GasPolicy) { g.MaxFeeNanoton = -1 },
		"huge max fee":      func(g *GasPolicy) { g.MaxFeeNanoton = MaxAllowedFeeNanoton + 1 },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			g := DefaultGasPolicy()
			mutate(&g)
			if err := g.Validate(); err == nil {
				t.Fatal("unsafe gas policy accepted")
			}
		})
	}
}

func TestGasOverrideApplies(t *testing.T) {
	base := DefaultGasPolicy()
	forward := int64(1_000_000)
	mode := uint8(1)
	expiry := 2 * time.Minute
	bounce := false
	fee := int64(10_000_000)
	got, err := base.Apply(GasOverride{
		ForwardNanoton: &forward,
		SendMode:       &mode,
		Expiry:         &expiry,
		Bounce:         &bounce,
		MaxFeeNanoton:  &fee,
	})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if got.ForwardNanoton != forward || got.SendMode != mode || got.Expiry != expiry || got.Bounce != bounce || got.MaxFeeNanoton != fee {
		t.Fatalf("override not applied: %+v", got)
	}
	if base.SendMode != 3 {
		t.Fatal("Apply mutated the receiver")
	}
}

func TestGasOverrideCannotWidenFeeCeiling(t *testing.T) {
	base := DefaultGasPolicy()
	tooHigh := base.MaxFeeNanoton + 1
	if _, err := base.Apply(GasOverride{MaxFeeNanoton: &tooHigh}); err == nil {
		t.Fatal("per-transfer fee above the policy ceiling was accepted")
	}
}

func TestGasOverrideRejectsCarryAll(t *testing.T) {
	base := DefaultGasPolicy()
	mode := uint8(CarryAllBalanceBit)
	if _, err := base.Apply(GasOverride{SendMode: &mode}); err == nil {
		t.Fatal("per-transfer carry-all send mode was accepted")
	}
}

func TestGasOverrideIsZero(t *testing.T) {
	if !(GasOverride{}).IsZero() {
		t.Fatal("empty override is not zero")
	}
	n := int64(0)
	if (GasOverride{ForwardNanoton: &n}).IsZero() {
		t.Fatal("non-empty override reported zero")
	}
}
