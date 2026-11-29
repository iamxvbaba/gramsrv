package ton

import (
	"fmt"
	"time"
)

// Gas bounds. These are deliberately conservative: a mistyped operator config
// must not be able to attach an enormous amount or drain a wallet.
const (
	// MaxForwardNanoton caps the extra value attached to one message (2 TON).
	MaxForwardNanoton = 2_000_000_000
	// MaxAllowedFeeNanoton caps the network fee telesrv is willing to spend on
	// one transfer (1 TON). It is a preflight guard, not an on-chain value.
	MaxAllowedFeeNanoton = 1_000_000_000
	// MinExpiry / MaxExpiry bound how long a signed external message stays valid.
	MinExpiry = 5 * time.Second
	MaxExpiry = 10 * time.Minute
	// CarryAllBalanceBit is the send-mode bit that moves the entire remaining
	// balance. It is refused in a policy because a transfer would otherwise drain
	// the account.
	CarryAllBalanceBit = 128
)

// GasPolicy is how telesrv spends on one on-chain transfer. The network fee
// itself is set by validators and cannot be dictated; what an operator controls
// is the send mode, whether extra value is attached for the recipient, whether
// an undeliverable transfer bounces, how long the signed message is valid, and
// the ceiling telesrv accepts for the estimated fee.
type GasPolicy struct {
	// ForwardNanoton is extra TON attached to the internal message on top of the
	// transferred amount. For a plain value transfer it is delivered to the
	// recipient with the amount (it is not a separate processing budget); it
	// lets a recipient that is not yet deployed process the incoming message.
	// Zero sends exactly the transferred amount.
	ForwardNanoton int64
	// SendMode is the TON message send mode. The default 3 pays the fee
	// separately and ignores action-phase errors. Bit 128 (carry all balance) is
	// rejected.
	SendMode uint8
	// Bounce asks the destination to return an undelivered transfer. It is safer
	// for value transfers and is the default.
	Bounce bool
	// Expiry bounds the validity of the signed external message.
	Expiry time.Duration
	// MaxFeeNanoton is the ceiling for the network fee. Because send mode 3 pays
	// the fee from the same balance, a transfer is refused unless the account also
	// covers this ceiling on top of the amount (a preflight reserve; the actual
	// validator-set fee is normally far lower).
	MaxFeeNanoton int64
}

// DefaultGasPolicy is the standard policy: no extra value, mode 3, bouncing,
// one minute of validity, and a 0.05 TON fee ceiling.
func DefaultGasPolicy() GasPolicy {
	return GasPolicy{
		ForwardNanoton: 0,
		SendMode:       3,
		Bounce:         true,
		Expiry:         60 * time.Second,
		MaxFeeNanoton:  50_000_000,
	}
}

// Validate rejects a policy that could not be honoured or would be unsafe.
func (g GasPolicy) Validate() error {
	if g.ForwardNanoton < 0 || g.ForwardNanoton > MaxForwardNanoton {
		return fmt.Errorf("%w: forward amount %d nanoton is out of range", ErrConfig, g.ForwardNanoton)
	}
	if g.SendMode&CarryAllBalanceBit != 0 {
		return fmt.Errorf("%w: send mode %d carries the whole balance", ErrConfig, g.SendMode)
	}
	if g.Expiry < MinExpiry || g.Expiry > MaxExpiry {
		return fmt.Errorf("%w: expiry %s is out of range", ErrConfig, g.Expiry)
	}
	if g.MaxFeeNanoton < 0 || g.MaxFeeNanoton > MaxAllowedFeeNanoton {
		return fmt.Errorf("%w: max fee %d nanoton is out of range", ErrConfig, g.MaxFeeNanoton)
	}
	return nil
}

// GasOverride customises one transfer without changing the deployment default.
// A nil field keeps the policy's value.
type GasOverride struct {
	ForwardNanoton *int64
	SendMode       *uint8
	Bounce         *bool
	Expiry         *time.Duration
	MaxFeeNanoton  *int64
}

// IsZero reports whether the override changes nothing.
func (o GasOverride) IsZero() bool {
	return o.ForwardNanoton == nil && o.SendMode == nil && o.Bounce == nil && o.Expiry == nil && o.MaxFeeNanoton == nil
}

// Apply returns the policy with the override applied, after validating the
// result. An override can never raise MaxFeeNanoton above the deployment
// policy's ceiling: per-transfer input must not widen an operator's safety cap.
func (g GasPolicy) Apply(o GasOverride) (GasPolicy, error) {
	if o.ForwardNanoton != nil {
		g.ForwardNanoton = *o.ForwardNanoton
	}
	if o.SendMode != nil {
		g.SendMode = *o.SendMode
	}
	if o.Bounce != nil {
		g.Bounce = *o.Bounce
	}
	if o.Expiry != nil {
		g.Expiry = *o.Expiry
	}
	if o.MaxFeeNanoton != nil {
		if *o.MaxFeeNanoton > g.MaxFeeNanoton {
			return GasPolicy{}, fmt.Errorf("%w: per-transfer max fee %d exceeds policy ceiling %d", ErrConfig, *o.MaxFeeNanoton, g.MaxFeeNanoton)
		}
		g.MaxFeeNanoton = *o.MaxFeeNanoton
	}
	if err := g.Validate(); err != nil {
		return GasPolicy{}, err
	}
	return g, nil
}
