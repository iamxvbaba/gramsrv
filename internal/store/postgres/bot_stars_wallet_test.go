package postgres

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"telesrv/internal/domain"
)

// A failed credit upsert must stop the wallet mutation before the transaction
// and receipt rows are written. Regression for the swallowed error in
// applyBotStarsWalletTx: the following statements shadowed err, so a failure
// here still attempted to persist a receipt (with balance 0).
func TestApplyBotStarsWalletTxReturnsCreditError(t *testing.T) {
	tx := &failingUpsertTx{err: errors.New("upsert failed")}
	_, err := (&StarGiftLifecycleStore{}).applyBotStarsWalletTx(context.Background(), tx, domain.BotStarsCredit{
		BotUserID: 1, PayerUserID: 2, Amount: 10,
		Reason: domain.StarsReasonBotInvoice, InvoiceKey: "invoice-1", Date: 1,
	})
	if !errors.Is(err, tx.err) {
		t.Fatalf("err = %v, want %v", err, tx.err)
	}
	if tx.execCalls != 0 {
		t.Fatalf("wrote %d rows after the credit upsert failed, want 0", tx.execCalls)
	}
}

// failingUpsertTx is a pgx.Tx whose single-row query fails, like an aborted
// balance upsert. Embedded unexpected methods panic, so only the credit path
// can be exercised.
type failingUpsertTx struct {
	pgx.Tx
	err       error
	execCalls int
}

func (t *failingUpsertTx) QueryRow(context.Context, string, ...any) pgx.Row {
	return failingUpsertRow{err: t.err}
}

func (t *failingUpsertTx) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	t.execCalls++
	return pgconn.CommandTag{}, nil
}

type failingUpsertRow struct{ err error }

func (r failingUpsertRow) Scan(...any) error { return r.err }
