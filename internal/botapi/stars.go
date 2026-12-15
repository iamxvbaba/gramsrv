package botapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"telesrv/internal/domain"
)

// starTransactionsGateway exposes the bot's wallet ledger to the HTTP Bot API
// (getStarTransactions). It is optional; the production Router implements it
// over the same bot wallet ledger as getMyStarBalance.
type starTransactionsGateway interface {
	BotAPIStarTransactions(ctx context.Context, botID int64, offset int64, limit int) ([]domain.StarsTransaction, error)
}

// InvoiceLinkGatewayService exposes message-less invoice links (Bot API
// createInvoiceLink) to the HTTP Bot API. It is optional.
type InvoiceLinkGatewayService interface {
	BotAPICreateInvoiceLink(ctx context.Context, botID int64, title, description, payload string, amount int64) (string, error)
}

type apiLabeledPrice struct {
	Label  string `json:"label"`
	Amount int64  `json:"amount"`
}

func (h *handler) createInvoiceLink(w http.ResponseWriter, r *http.Request, botID int64) {
	gateway, ok := h.gateway.(InvoiceLinkGatewayService)
	if !ok {
		writeAPIError(w, http.StatusNotImplemented, "METHOD_NOT_FOUND")
		return
	}
	values, err := requestValues(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	currency := strings.TrimSpace(values["currency"])
	if currency != "" && !strings.EqualFold(currency, domain.PremiumCurrencyStars) {
		writeAPIError(w, http.StatusBadRequest, "CURRENCY_INVALID")
		return
	}
	if strings.TrimSpace(values["provider_token"]) != "" {
		writeAPIError(w, http.StatusBadRequest, "CURRENCY_INVALID")
		return
	}
	var prices []apiLabeledPrice
	if err := json.Unmarshal([]byte(values["prices"]), &prices); err != nil || len(prices) != 1 {
		writeAPIError(w, http.StatusBadRequest, "AMOUNT_INVALID")
		return
	}
	// telesrv settles XTR only, and a Stars invoice carries exactly one price.
	amount := prices[0].Amount
	if amount <= 0 {
		writeAPIError(w, http.StatusBadRequest, "AMOUNT_INVALID")
		return
	}
	title := strings.TrimSpace(values["title"])
	if title == "" {
		writeAPIError(w, http.StatusBadRequest, "TITLE_INVALID")
		return
	}
	url, err := gateway.BotAPICreateInvoiceLink(r.Context(), botID, title, values["description"], values["payload"], amount)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	writeAPIOK(w, url)
}

func (h *handler) getStarTransactions(w http.ResponseWriter, r *http.Request, botID int64) {
	gateway, ok := h.gateway.(starTransactionsGateway)
	if !ok {
		writeAPIError(w, http.StatusNotImplemented, "METHOD_NOT_FOUND")
		return
	}
	values, err := requestValues(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	offset := int64(apiInt(values["offset"], 0))
	if offset < 0 {
		writeAPIError(w, http.StatusBadRequest, "OFFSET_INVALID")
		return
	}
	if offset > 10000 {
		offset = 10000
	}
	limit := apiInt(values["limit"], 100)
	if limit <= 0 {
		limit = 100
	}
	if limit > 100 {
		limit = 100
	}
	txns, err := gateway.BotAPIStarTransactions(r.Context(), botID, offset, limit)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR")
		return
	}
	out := make([]map[string]any, 0, len(txns))
	for _, tx := range txns {
		out = append(out, apiStarTransaction(tx))
	}
	writeAPIOK(w, map[string]any{"transactions": out})
}

func apiStarTransaction(tx domain.StarsTransaction) map[string]any {
	return map[string]any{
		"id":     strconv.FormatInt(tx.ID, 10),
		"amount": tx.Amount,
		"date":   tx.Date,
		"source": apiStarTransactionSource(tx),
	}
}

func apiStarTransactionSource(tx domain.StarsTransaction) map[string]any {
	switch tx.Reason {
	case domain.StarsReasonBotInvoice, domain.StarsReasonBotRefund:
		source := map[string]any{
			"type":                       "invoice_payment",
			"invoice_payload":            "",
			"telegram_payment_charge_id": "",
			"provider_payment_charge_id": "",
		}
		if tx.Description != "" {
			source["description"] = tx.Description
		}
		return source
	case domain.StarsReasonBotSpend:
		return map[string]any{"type": "purchase", "invoice_payload": ""}
	default:
		if tx.Amount < 0 {
			return map[string]any{"type": "purchase", "invoice_payload": ""}
		}
		return map[string]any{
			"type":                       "invoice_payment",
			"invoice_payload":            "",
			"telegram_payment_charge_id": "",
			"provider_payment_charge_id": "",
		}
	}
}
