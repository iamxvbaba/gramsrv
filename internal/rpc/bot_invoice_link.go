package rpc

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tgerr"

	"telesrv/internal/domain"
	"telesrv/internal/store"
)

// Message-less XTR invoice links (Bot API createInvoiceLink). The slug is the
// payment form / settlement key, mirroring the message-anchored bot_invoices
// flow but without a chat message.

const (
	botInvoiceLinkFormIDBase int64 = 0x424F5401
	// botInvoiceLinkPublicPrefix is the canonical invoice-link URL prefix. Like
	// t.me, a client that understands the slug resolves it to the bot invoice.
	botInvoiceLinkPublicPrefix = "https://t.me/$"
)

// BotAPICreateInvoiceLink implements the Bot API createInvoiceLink: it stores a
// message-less XTR invoice and returns its public URL.
func (r *Router) BotAPICreateInvoiceLink(ctx context.Context, botID int64, title, description, payload string, amount int64) (string, error) {
	if r == nil || r.deps.Bots == nil || botID == 0 {
		return "", errors.New("BOT_INVALID")
	}
	if amount <= 0 {
		return "", errors.New("AMOUNT_INVALID")
	}
	title = strings.TrimSpace(title)
	if title == "" || utf8.RuneCountInString(title) > domain.BotInvoiceMaxTitle {
		return "", errors.New("TITLE_INVALID")
	}
	if utf8.RuneCountInString(description) > domain.BotInvoiceMaxDescription {
		return "", errors.New("DESCRIPTION_INVALID")
	}
	if len(payload) > domain.BotInvoiceMaxPayload {
		return "", errors.New("PAYLOAD_INVALID")
	}
	link, err := r.deps.Bots.CreateBotInvoiceLink(ctx, botID, title, description, payload, amount)
	if err != nil {
		if errors.Is(err, domain.ErrBotInvoiceInvalid) {
			return "", errors.New("INVOICE_INVALID")
		}
		return "", errors.New("INTERNAL_SERVER_ERROR")
	}
	return botInvoiceLinkPublicPrefix + link.Slug, nil
}

func botInvoiceLinkFormID(link domain.BotInvoiceLink) int64 {
	return botInvoiceLinkFormIDBase + link.ID
}

// botInvoiceLinkPaymentForm answers payments.getPaymentForm for a link invoice.
func (r *Router) botInvoiceLinkPaymentForm(ctx context.Context, viewerID int64, slug string) (tg.PaymentsPaymentFormClass, error) {
	if r.deps.Bots == nil {
		return nil, notImplementedErr()
	}
	link, found, err := r.deps.Bots.BotInvoiceLinkBySlug(ctx, slug)
	if err != nil {
		if errors.Is(err, domain.ErrBotInvoiceInvalid) {
			return nil, tgerr.New(400, "INVOICE_INVALID")
		}
		return nil, internalErr()
	}
	if !found {
		return nil, tgerr.New(400, "INVOICE_INVALID")
	}
	if link.Paid {
		return nil, tgerr.New(400, "INVOICE_ALREADY_PAID")
	}
	if link.Refunded {
		return nil, tgerr.New(400, "INVOICE_REFUNDED")
	}
	bot, found, err := r.deps.Users.ByID(ctx, viewerID, link.BotUserID)
	if err != nil {
		return nil, internalErr()
	}
	if !found {
		return nil, tgerr.New(400, "INVOICE_INVALID")
	}
	return &tg.PaymentsPaymentFormStars{
		FormID:      botInvoiceLinkFormID(link),
		BotID:       link.BotUserID,
		Title:       link.Title,
		Description: link.Description,
		Invoice: tg.Invoice{
			Currency: domain.PremiumCurrencyStars,
			Prices: []tg.LabeledPrice{{
				Label:  link.Title,
				Amount: link.Amount,
			}},
		},
		Users: tgUsersForViewer(viewerID, []domain.User{bot}),
	}, nil
}

// botInvoiceLinkSettle commits a link-invoice payment through the same durable
// aggregate as PayBotInvoice: both ledgers, the receipt message and the bot
// notification commit together.
func (r *Router) botInvoiceLinkSettle(ctx context.Context, userID, formID int64, inv *tg.InputInvoiceSlug) (tg.PaymentsPaymentResultClass, bool, error) {
	if r.deps.Bots == nil || r.deps.Stars == nil {
		return nil, false, notImplementedErr()
	}
	link, found, err := r.deps.Bots.BotInvoiceLinkBySlug(ctx, inv.Slug)
	if err != nil {
		if errors.Is(err, domain.ErrBotInvoiceInvalid) {
			return nil, true, tgerr.New(400, "INVOICE_INVALID")
		}
		return nil, true, internalErr()
	}
	if !found {
		return nil, true, tgerr.New(400, "INVOICE_INVALID")
	}
	if formID != botInvoiceLinkFormID(link) {
		return nil, true, tgerr.New(400, "PAYMENT_FORM_INVALID")
	}
	if link.Refunded {
		return nil, true, tgerr.New(400, "INVOICE_REFUNDED")
	}
	payments, ok := r.deps.Bots.(store.BotInvoiceLinkPayments)
	if !ok {
		return nil, true, notImplementedErr()
	}
	if !link.Settled() {
		if err := r.runPreCheckout(ctx, link.BotUserID, userID, link.Currency, link.Amount, link.Payload); err != nil {
			return nil, true, err
		}
	}
	if _, err := r.deps.Stars.GetBalance(ctx, userID); err != nil {
		return nil, true, starsErr(err)
	}
	sent, err := payments.PayBotInvoiceLink(ctx, link.ID, userID, int(r.clock.Now().Unix()))
	if err != nil {
		return nil, true, starsErr(err)
	}
	r.notifyBotAPIUpdate(link.BotUserID)
	return &tg.PaymentsPaymentResult{Updates: tgPrivateSendResultUpdates(sent, 0, false, nil, nil)}, true, nil
}
