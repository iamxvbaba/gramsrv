package adminapi

import (
	"net/http"
	"strconv"
	"strings"
)

func (s *Server) handlePaymentProviders(w http.ResponseWriter, r *http.Request) {
	if s.payments == nil {
		writeError(w, http.StatusServiceUnavailable, "payment providers are not configured")
		return
	}
	providers := s.payments.Providers()
	out := make([]map[string]any, 0, len(providers))
	for _, p := range providers {
		out = append(out, map[string]any{
			"id":           p.ID,
			"display_name": p.DisplayName,
			"kind":         p.Kind,
			"currency":     p.Currency,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"providers": out})
}

func (s *Server) handlePaymentIntents(w http.ResponseWriter, r *http.Request) {
	if s.payments == nil {
		writeError(w, http.StatusServiceUnavailable, "payment providers are not configured")
		return
	}
	limit := 50
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 500 {
			limit = n
		}
	}
	intents, err := s.payments.PaymentIntents(r.Context(), limit)
	if err != nil {
		s.log.Warn("list payment intents failed")
		writeError(w, http.StatusInternalServerError, "list payment intents failed")
		return
	}
	out := make([]map[string]any, 0, len(intents))
	for _, it := range intents {
		out = append(out, map[string]any{
			"token":               it.Token,
			"form_id":             strconv.FormatInt(it.FormID, 10),
			"buyer_user_id":       strconv.FormatInt(it.BuyerUserID, 10),
			"product":             string(it.Product),
			"provider":            it.Provider,
			"provider_payment_id": it.ProviderPaymentID,
			"status":              string(it.Status),
			"display_currency":    it.DisplayCurrency,
			"display_amount":      it.DisplayAmount,
			"charge_currency":     it.ChargeCurrency,
			"charge_amount":       it.ChargeAmount,
			"created_at":          it.CreatedAt,
			"expires_at":          it.ExpiresAt,
			"paid_at":             it.PaidAt,
			"settled_at":          it.SettledAt,
			"settle_attempts":     it.SettleAttempts,
			"needs_attention":     it.NeedsAttention,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"intents": out})
}

func (s *Server) handlePaymentIntentRetry(w http.ResponseWriter, r *http.Request) {
	if s.payments == nil {
		writeError(w, http.StatusServiceUnavailable, "payment providers are not configured")
		return
	}
	token := strings.TrimSpace(r.PathValue("token"))
	if token == "" {
		writeError(w, http.StatusBadRequest, "missing intent token")
		return
	}
	reset, err := s.payments.Retry(r.Context(), token)
	if err != nil {
		s.log.Warn("retry payment intent failed")
		writeError(w, http.StatusInternalServerError, "retry failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"reset": reset})
}

func (s *Server) handlePaymentReconcile(w http.ResponseWriter, r *http.Request) {
	if s.payments == nil {
		writeError(w, http.StatusServiceUnavailable, "payment providers are not configured")
		return
	}
	settled, err := s.payments.ReconcileOnce(r.Context())
	if err != nil {
		s.log.Warn("reconcile payment intents failed")
		writeError(w, http.StatusInternalServerError, "reconcile failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"settled": settled})
}
