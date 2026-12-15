package store

import (
	"context"
	"telesrv/internal/domain"
)

// BotInvoicePayments commits invoice state, both ledgers, messages and durable delivery together.
// There is no in-memory or multi-store fallback.
type BotInvoicePayments interface {
	CreateBotInvoiceMessage(context.Context, domain.BotInvoice, domain.SendPrivateTextRequest) (domain.SendPrivateTextResult, error)
	PayBotInvoice(context.Context, int64, int64, int) (domain.SendPrivateTextResult, error)
	RefundBotInvoice(context.Context, int64, int64, string, int) error
}

// BotInvoiceLinkPayments settles a message-less invoice link (Bot API
// createInvoiceLink) in one durable transaction: both ledgers and the payer's
// receipt message commit together. Like BotInvoicePayments there is no
// in-memory fallback.
type BotInvoiceLinkPayments interface {
	PayBotInvoiceLink(context.Context, int64, int64, int) (domain.SendPrivateTextResult, error)
	RefundBotInvoiceLink(context.Context, int64, int64, string, int) error
}
