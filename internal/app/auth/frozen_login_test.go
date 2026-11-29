package auth

import (
	"context"
	"testing"

	"telesrv/internal/domain"
)

type fakeLoginFreezes struct {
	frozen bool
	err    error
}

func (f fakeLoginFreezes) AccountFreeze(context.Context, int64) (domain.AccountFreeze, bool, error) {
	if f.err != nil {
		return domain.AccountFreeze{}, false, f.err
	}
	return domain.AccountFreeze{Frozen: f.frozen}, true, nil
}

func TestLoginFrozenGate(t *testing.T) {
	ctx := context.Background()

	banning := &Service{accountFreeze: fakeLoginFreezes{frozen: true}, frozenLoginBlock: true}
	if frozen, err := banning.loginFrozen(ctx, 7); err != nil || !frozen {
		t.Fatalf("ban mode: frozen=%v err=%v, want true/nil", frozen, err)
	}

	readonly := &Service{accountFreeze: fakeLoginFreezes{frozen: true}, frozenLoginBlock: false}
	if frozen, err := readonly.loginFrozen(ctx, 7); err != nil || frozen {
		t.Fatalf("readonly mode: frozen=%v err=%v, want false/nil", frozen, err)
	}

	unconfigured := &Service{}
	if frozen, err := unconfigured.loginFrozen(ctx, 7); err != nil || frozen {
		t.Fatalf("unconfigured: frozen=%v err=%v, want false/nil", frozen, err)
	}

	zeroUser := &Service{accountFreeze: fakeLoginFreezes{frozen: true}, frozenLoginBlock: true}
	if frozen, err := zeroUser.loginFrozen(ctx, 0); err != nil || frozen {
		t.Fatalf("zero user: frozen=%v err=%v, want false/nil", frozen, err)
	}
}
