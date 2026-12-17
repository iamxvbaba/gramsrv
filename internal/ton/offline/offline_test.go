package offline

import (
	"context"
	"crypto/ed25519"
	"errors"
	"testing"

	"github.com/xssnick/tonutils-go/address"
	"github.com/xssnick/tonutils-go/tlb"
	"github.com/xssnick/tonutils-go/tvm/cell"

	"telesrv/internal/ton"
)

func senderAndDest(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey, *tlb.StateInit, string, string) {
	t.Helper()
	pub, priv, _ := ed25519.GenerateKey(nil)
	stateInit, sender, err := ton.WalletEngineAccount(pub, false)
	if err != nil {
		t.Fatalf("account: %v", err)
	}
	destHash := make([]byte, 32)
	for i := range destHash {
		destHash[i] = byte(0x70 + i)
	}
	dest := address.NewAddress(0, 0, destHash)
	return pub, priv, stateInit, sender.String(), dest.String()
}

func signedExternal(t *testing.T, priv ed25519.PrivateKey, sender, dest string, amount int64, seqno uint32, comment string, stateInit *tlb.StateInit) *tlb.ExternalMessage {
	t.Helper()
	dst, err := ton.ParseAddress(dest)
	if err != nil {
		t.Fatalf("dest: %v", err)
	}
	body, err := ton.BuildWalletEngineTransferBody(dst, amount, comment, seqno, 1_900_000_000, 3, false, false)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	sig := ed25519.Sign(priv, body.Hash())
	signed := cell.BeginCell().MustStoreSlice(sig, 512).MustStoreRef(body).EndCell()
	ext := &tlb.ExternalMessage{Body: signed}
	senderAddr, _ := ton.ParseAddress(sender)
	ext.DstAddr = senderAddr
	ext.StateInit = stateInit
	return ext
}

func TestOfflineChainTransfersValue(t *testing.T) {
	c := New(ton.NetworkMainnet)
	_, priv, stateInit, sender, dest := senderAndDest(t)
	if err := c.Credit(sender, 5_000_000_000); err != nil {
		t.Fatalf("credit: %v", err)
	}
	if err := c.SendExternal(context.Background(), signedExternal(t, priv, sender, dest, 2_000_000_000, 0, "hi", stateInit)); err != nil {
		t.Fatalf("send: %v", err)
	}
	if got := c.Balance(sender); got != 3_000_000_000 {
		t.Fatalf("sender balance = %d, want 3000000000", got)
	}
	if got := c.Balance(dest); got != 2_000_000_000 {
		t.Fatalf("dest balance = %d, want 2000000000", got)
	}
	acc, _ := c.Account(context.Background(), sender)
	if !acc.Active {
		t.Fatal("wallet was not deployed")
	}
	seqno, _ := c.Seqno(context.Background(), sender)
	if seqno != 1 {
		t.Fatalf("seqno = %d, want 1", seqno)
	}
}

func TestOfflineChainRejectsReplayAndInsufficient(t *testing.T) {
	c := New(ton.NetworkMainnet)
	_, priv, stateInit, sender, dest := senderAndDest(t)
	_ = c.Credit(sender, 1_000_000_000)
	ext := signedExternal(t, priv, sender, dest, 500_000_000, 0, "", stateInit)
	if err := c.SendExternal(context.Background(), ext); err != nil {
		t.Fatalf("first send: %v", err)
	}
	if err := c.SendExternal(context.Background(), ext); !errors.Is(err, ErrSeqnoMismatch) {
		t.Fatalf("replay err = %v, want ErrSeqnoMismatch", err)
	}
	tooMuch := signedExternal(t, priv, sender, dest, 5_000_000_000, 1, "", nil)
	if err := c.SendExternal(context.Background(), tooMuch); !errors.Is(err, ErrInsufficientBalance) {
		t.Fatalf("insufficient err = %v, want ErrInsufficientBalance", err)
	}
}

func TestOfflineChainRollsBackDeployOnFailedStakingMessage(t *testing.T) {
	c := New(ton.NetworkMainnet)
	_, priv, stateInit, sender, _ := senderAndDest(t)
	poolHash := make([]byte, 32)
	for i := range poolHash {
		poolHash[i] = byte(0x30 + i)
	}
	pool := address.NewAddress(0, 0, poolHash)
	c.SetStakingPoolAddress(pool.String())
	if err := c.Credit(sender, 1); err != nil {
		t.Fatalf("credit: %v", err)
	}
	senderAddr, _ := ton.ParseAddress(sender)
	ownerAddr, _ := ton.ParseAddress(sender)
	stakingBody, err := ton.BuildStakingDepositBody(1, ownerAddr, 100)
	if err != nil {
		t.Fatalf("build staking body: %v", err)
	}
	transferBody, err := ton.BuildWalletEngineTransferBodyWithBody(pool, 0, stakingBody, 0, 1_900_000_000, 3, false, false)
	if err != nil {
		t.Fatalf("build transfer: %v", err)
	}
	sig := ed25519.Sign(priv, transferBody.Hash())
	signed := cell.BeginCell().MustStoreSlice(sig, 512).MustStoreRef(transferBody).EndCell()
	if err := c.SendExternal(context.Background(), &tlb.ExternalMessage{
		DstAddr: senderAddr, StateInit: stateInit, Body: signed,
	}); !errors.Is(err, ton.ErrStakingInsufficient) {
		t.Fatalf("failed staking send err = %v, want ErrStakingInsufficient", err)
	}
	account, err := c.Account(context.Background(), sender)
	if err != nil || account.Active || account.BalanceNanoton != 1 {
		t.Fatalf("account after failed deploy = %+v/%v, want inactive balance 1", account, err)
	}
	if seqno, _ := c.Seqno(context.Background(), sender); seqno != 0 {
		t.Fatalf("seqno after failed deploy = %d, want 0", seqno)
	}
}

func TestOfflineChainRejectsWrongDeploy(t *testing.T) {
	c := New(ton.NetworkMainnet)
	_, priv, _, sender, dest := senderAndDest(t)
	_ = c.Credit(sender, 1_000_000_000)
	// A StateInit for a different key does not hash to the sender address.
	otherPub, _, _ := ed25519.GenerateKey(nil)
	wrongInit, _, _ := ton.WalletEngineAccount(otherPub, false)
	if err := c.SendExternal(context.Background(), signedExternal(t, priv, sender, dest, 1, 0, "", wrongInit)); !errors.Is(err, ErrBadDeploy) {
		t.Fatalf("wrong deploy err = %v, want ErrBadDeploy", err)
	}
}

func TestOfflineChainHistoryPagesNewestFirst(t *testing.T) {
	c := New(ton.NetworkMainnet)
	_, priv, stateInit, sender, dest := senderAndDest(t)
	_ = c.Credit(sender, 10_000_000_000)
	for i := uint32(0); i < 3; i++ {
		if err := c.SendExternal(context.Background(), signedExternal(t, priv, sender, dest, 1_000_000_000, i, "note", stateInitOrNil(stateInit, i))); err != nil {
			t.Fatalf("send %d: %v", i, err)
		}
	}
	page, cursor, err := c.Transactions(context.Background(), sender, 2, "")
	if err != nil {
		t.Fatalf("history: %v", err)
	}
	if len(page) != 2 || cursor == "" {
		t.Fatalf("page len=%d cursor=%q", len(page), cursor)
	}
	if page[0].Seqno != 2 || page[1].Seqno != 1 {
		t.Fatalf("order wrong: %+v", page)
	}
	next, cursor2, err := c.Transactions(context.Background(), sender, 2, cursor)
	if err != nil || len(next) != 1 || cursor2 != "" {
		t.Fatalf("second page len=%d cursor=%q err=%v", len(next), cursor2, err)
	}
	if next[0].Seqno != 0 {
		t.Fatalf("first transfer seqno = %d", next[0].Seqno)
	}
}

// stateInitOrNil returns the deploy StateInit only for the first transfer.
func stateInitOrNil(init *tlb.StateInit, seqno uint32) *tlb.StateInit {
	if seqno == 0 {
		return init
	}
	return nil
}
