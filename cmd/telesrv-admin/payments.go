package main

import (
	"io"
	"net/http"
	"net/url"
	"strings"
)

// Payment-provider reads are proxied to the internal Admin API, which owns the
// configured provider registry and the intent store. The panel enforces
// payments.manage before proxying; the upstream API checks the bearer token too.
func (s *server) handlePaymentProvidersAPI(w http.ResponseWriter, r *http.Request) {
	s.proxyAdminJSONNoStore(w, r, "/v1/payments/providers", 1<<20)
}

func (s *server) handlePaymentIntentsAPI(w http.ResponseWriter, r *http.Request) {
	s.proxyAdminJSONNoStore(w, r, "/v1/payments/intents?limit=100", 2<<20)
}

// handlePaymentReconcileAPI triggers a reconciliation sweep and returns
// {"settled": n}. It is a POST proxy because the sweep mutates intent state.
func (s *server) handlePaymentReconcileAPI(w http.ResponseWriter, r *http.Request) {
	s.proxyAdminPostNoStore(w, r, "/v1/payments/reconcile")
}

// handlePaymentIntentRetryAPI clears a paid intent's needs_attention flag so it
// rejoins the reconciler sweep.
func (s *server) handlePaymentIntentRetryAPI(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimSpace(r.PathValue("token"))
	if token == "" {
		writeAPIError(w, http.StatusBadRequest, "missing intent token")
		return
	}
	s.proxyAdminPostNoStore(w, r, "/v1/payments/intents/"+url.PathEscape(token)+"/retry")
}

// proxyAdminPostNoStore forwards a mutating payment request to the admin API and
// copies its response verbatim.
func (s *server) proxyAdminPostNoStore(w http.ResponseWriter, r *http.Request, apiPath string) {
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, s.cfg.AdminAPIURL+apiPath, nil)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}
	req.Header.Set("Authorization", "Bearer "+s.cfg.AdminAPIToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		writeAPIError(w, http.StatusBadGateway, err.Error())
		return
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		writeAPIError(w, http.StatusBadGateway, "invalid admin api response")
		return
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		writeAPIError(w, resp.StatusCode, string(raw))
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(raw)
}
