package postgres

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"telesrv/internal/domain"
	"telesrv/internal/store"
)

// Message-less XTR invoice links (Bot API createInvoiceLink). The slug is the
// settlement key; there is no chat message to anchor the price to.

const botInvoiceLinkColumns = `id,slug,bot_user_id,title,description,amount,currency,
	payload,charge_id,payer_user_id,paid,refunded,paid_at,date`

func scanBotInvoiceLink(row interface {
	Scan(dest ...any) error
}) (domain.BotInvoiceLink, error) {
	var (
		link   domain.BotInvoiceLink
		date   int32
		paidAt int32
	)
	err := row.Scan(
		&link.ID, &link.Slug, &link.BotUserID, &link.Title, &link.Description,
		&link.Amount, &link.Currency, &link.Payload, &link.ChargeID,
		&link.PayerID, &link.Paid, &link.Refunded, &paidAt, &date,
	)
	if err != nil {
		return domain.BotInvoiceLink{}, err
	}
	link.PaidAt = int(paidAt)
	link.Date = int(date)
	return link, nil
}

// CreateBotInvoiceLink stores a new link invoice. The unique slug index makes a
// collision (a re-generated slug) an error rather than an overwrite.
func (s *BotStore) CreateBotInvoiceLink(ctx context.Context, link domain.BotInvoiceLink) (domain.BotInvoiceLink, error) {
	if !link.Valid() {
		return domain.BotInvoiceLink{}, domain.ErrBotInvoiceInvalid
	}
	row := s.db.QueryRow(ctx, `INSERT INTO bot_invoice_links
		(slug,bot_user_id,title,description,amount,currency,payload,date)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8)
		RETURNING `+botInvoiceLinkColumns,
		link.Slug, link.BotUserID, link.Title, link.Description, link.Amount,
		link.Currency, link.Payload, link.Date)
	stored, err := scanBotInvoiceLink(row)
	if err != nil {
		return domain.BotInvoiceLink{}, err
	}
	return stored, nil
}

// BotInvoiceLinkBySlug resolves the link a client referenced through
// inputInvoiceSlug.
func (s *BotStore) BotInvoiceLinkBySlug(ctx context.Context, slug string) (domain.BotInvoiceLink, bool, error) {
	if slug == "" {
		return domain.BotInvoiceLink{}, false, domain.ErrBotInvoiceInvalid
	}
	row := s.db.QueryRow(ctx, `SELECT `+botInvoiceLinkColumns+` FROM bot_invoice_links WHERE slug=$1`, slug)
	link, err := scanBotInvoiceLink(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.BotInvoiceLink{}, false, nil
	}
	if err != nil {
		return domain.BotInvoiceLink{}, false, err
	}
	return link, true, nil
}

// BotInvoiceLinkByCharge resolves a link invoice by the charge id the client
// reported, leaving it untouched so the caller can check ownership before
// acting.
func (s *BotStore) BotInvoiceLinkByCharge(ctx context.Context, chargeID string) (domain.BotInvoiceLink, bool, error) {
	if chargeID == "" {
		return domain.BotInvoiceLink{}, false, domain.ErrBotInvoiceInvalid
	}
	link, err := scanBotInvoiceLink(s.db.QueryRow(ctx, `SELECT `+botInvoiceLinkColumns+` FROM bot_invoice_links WHERE charge_id=$1`, chargeID))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.BotInvoiceLink{}, false, nil
	}
	if err != nil {
		return domain.BotInvoiceLink{}, false, err
	}
	return link, true, nil
}

var _ store.BotInvoiceLinkPayments = (*MessageStore)(nil)

// RefundBotInvoiceLink reverses the exact Stars a link-invoice charge credited,
// mirroring RefundBotInvoice.
func (s *MessageStore) RefundBotInvoiceLink(ctx context.Context, botID, payerID int64, chargeID string, date int) error {
	if botID <= 0 || payerID <= 0 || chargeID == "" || date <= 0 {
		return domain.ErrBotInvoiceInvalid
	}
	return withTx(ctx, s.db, "refund bot invoice link", func(tx pgx.Tx) error {
		if err := lockUsersForUpdate(ctx, tx, botID, payerID); err != nil {
			return err
		}
		link, err := scanBotInvoiceLink(tx.QueryRow(ctx, `SELECT `+botInvoiceLinkColumns+` FROM bot_invoice_links WHERE charge_id=$1 AND bot_user_id=$2 AND payer_user_id=$3 FOR UPDATE`, chargeID, botID, payerID))
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.ErrBotInvoiceNotFound
		}
		if err != nil {
			return err
		}
		if !link.Paid {
			return domain.ErrBotInvoiceInvalid
		}
		if link.Refunded {
			return nil
		}
		lifecycle := &StarGiftLifecycleStore{db: tx}
		if _, err := lifecycle.applyBotStarsWalletTx(ctx, tx, domain.BotStarsCredit{BotUserID: botID, PayerUserID: payerID, Amount: -link.Amount, Reason: domain.StarsReasonBotRefund, InvoiceKey: chargeID + "-refund", Date: date}); err != nil {
			return err
		}
		if _, err := NewStarsStore(tx).Credit(ctx, payerID, link.Amount, domain.StarsReasonBotRefund, domain.Peer{Type: domain.PeerTypeUser, ID: botID}, date, link.Title, ""); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE bot_invoice_links SET refunded=true WHERE id=$1`, link.ID)
		return err
	})
}

// PayBotInvoiceLink settles a link invoice exactly like PayBotInvoice: the payer
// is debited, the bot wallet credited, the link flagged paid and a receipt
// message delivered in the payer's private chat with the bot.
func (s *MessageStore) PayBotInvoiceLink(ctx context.Context, linkID, payerID int64, date int) (domain.SendPrivateTextResult, error) {
	if linkID <= 0 || payerID <= 0 || date <= 0 {
		return domain.SendPrivateTextResult{}, domain.ErrBotInvoiceInvalid
	}
	link, err := scanBotInvoiceLink(s.db.QueryRow(ctx, `SELECT `+botInvoiceLinkColumns+` FROM bot_invoice_links WHERE id=$1`, linkID))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.SendPrivateTextResult{}, domain.ErrBotInvoiceNotFound
	}
	if err != nil {
		return domain.SendPrivateTextResult{}, err
	}
	if link.Refunded {
		return domain.SendPrivateTextResult{}, domain.ErrBotInvoiceRefunded
	}
	if link.Paid && link.PayerID != payerID {
		return domain.SendPrivateTextResult{}, domain.ErrBotInvoiceInvalid
	}
	chargeID := fmt.Sprintf("botinvlink-%d", link.ID)
	fingerprint := sha256.Sum256([]byte(fmt.Sprintf("bot-invoice-link-payment:%d:%d", link.ID, payerID)))
	req := domain.SendPrivateTextRequest{
		SenderUserID: payerID, RecipientUserID: link.BotUserID, RandomID: lifecycleCommandRandomID("bot-invoice-link-payment", payerID, chargeID), Date: date,
		IdempotencyFingerprint: fingerprint[:],
		Media: &domain.MessageMedia{Kind: domain.MessageMediaKindService, ServiceAction: &domain.MessageServiceAction{
			Kind: domain.MessageServiceActionPayment, Payment: &domain.MessagePaymentAction{Currency: link.Currency, TotalAmount: link.Amount, Payload: link.Payload, ChargeID: chargeID, ProviderChargeID: chargeID, Title: link.Title, Description: link.Description}}},
	}
	return s.sendPrivateTextWithHooks(ctx, req, privateSendTxHooks{
		before: func(ctx context.Context, tx pgx.Tx, _ *domain.SendPrivateTextRequest) error {
			locked, err := scanBotInvoiceLink(tx.QueryRow(ctx, `SELECT `+botInvoiceLinkColumns+` FROM bot_invoice_links WHERE id=$1 FOR UPDATE`, linkID))
			if err != nil {
				return err
			}
			if locked.Paid || locked.Refunded {
				return domain.ErrBotInvoiceSettled
			}
			peer := domain.Peer{Type: domain.PeerTypeUser, ID: link.BotUserID}
			if _, err := NewStarsStore(tx).Debit(ctx, payerID, link.Amount, domain.StarsReasonBotInvoice, peer, date, link.Title, ""); err != nil {
				return err
			}
			lifecycle := &StarGiftLifecycleStore{db: tx}
			if _, err := lifecycle.applyBotStarsWalletTx(ctx, tx, domain.BotStarsCredit{BotUserID: link.BotUserID, PayerUserID: payerID, Amount: link.Amount, Reason: domain.StarsReasonBotInvoice, InvoiceKey: chargeID, Date: date}); err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `UPDATE bot_invoice_links SET paid=true,charge_id=$2,payer_user_id=$3,paid_at=$4 WHERE id=$1`, linkID, chargeID, payerID, date)
			return err
		},
		after: func(ctx context.Context, tx pgx.Tx, sent domain.SendPrivateTextResult) error {
			_, _, err := NewBotAPIUpdateStore(tx).EnqueueBotAPIUpdate(ctx, domain.EnqueueBotAPIUpdateRequest{
				BotUserID: link.BotUserID, Kind: domain.BotAPIUpdateMessage, Peer: sent.RecipientMessage.Peer, MessageID: sent.RecipientMessage.ID, SourcePts: sent.RecipientEvent.Pts, Date: date,
			})
			return err
		},
	})
}
