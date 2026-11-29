package main

import (
	"bytes"
	"io"
	"net/http"
	"strconv"
)

// Name-auction admin surface. The auction engine lives in the admin API
// (/v1/name-auctions); this binary authenticates the panel session, enforces the
// username rights, and proxies the call.
func (s *server) handleNameAuctionsAPI(w http.ResponseWriter, r *http.Request) {
	suffix := "/v1/name-auctions"
	if r.URL.RawQuery != "" {
		suffix += "?" + r.URL.RawQuery
	}
	s.proxyAdminJSONNoStore(w, r, suffix, 2<<20)
}

func (s *server) handleNameAuctionBidsAPI(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeAPIError(w, http.StatusBadRequest, "invalid id")
		return
	}
	suffix := "/v1/name-auctions/" + strconv.FormatInt(id, 10) + "/bids"
	if r.URL.RawQuery != "" {
		suffix += "?" + r.URL.RawQuery
	}
	s.proxyAdminJSONNoStore(w, r, suffix, 2<<20)
}

func (s *server) handleOpenNameAuctionAPI(w http.ResponseWriter, r *http.Request) {
	s.proxyAdminPost(w, r, "/v1/name-auctions/open")
}

func (s *server) handleBidNameAuctionAPI(w http.ResponseWriter, r *http.Request) {
	s.proxyAdminPost(w, r, "/v1/name-auctions/bid")
}

func (s *server) handleSettleNameAuctionAPI(w http.ResponseWriter, r *http.Request) {
	s.proxyAdminPost(w, r, "/v1/name-auctions/settle")
}

// proxyAdminPost forwards a JSON body to the admin API and relays the status and
// body verbatim (the name-auction endpoints return an object, not a command
// result).
func (s *server) proxyAdminPost(w http.ResponseWriter, r *http.Request, apiPath string) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid body")
		return
	}
	if len(bytes.TrimSpace(body)) == 0 {
		body = []byte("{}")
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, s.cfg.AdminAPIURL+apiPath, bytes.NewReader(body))
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}
	req.Header.Set("Authorization", "Bearer "+s.cfg.AdminAPIToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		writeAPIError(w, http.StatusBadGateway, err.Error())
		return
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(raw)
}
