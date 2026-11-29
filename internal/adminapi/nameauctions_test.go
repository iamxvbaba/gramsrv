package adminapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	nameauctionapp "telesrv/internal/app/nameauction"
	"telesrv/internal/domain"
)

type nameAuctionFakeService struct {
	fakeService
	opened  nameauctionapp.OpenRequest
	auction domain.NameAuction
}

func (f *nameAuctionFakeService) OpenNameAuction(_ context.Context, req nameauctionapp.OpenRequest) (domain.NameAuction, error) {
	f.opened = req
	return f.auction, nil
}
func (f *nameAuctionFakeService) BidNameAuction(context.Context, int64, string, int64) (domain.NameAuction, error) {
	return f.auction, nil
}
func (f *nameAuctionFakeService) SettleNameAuction(context.Context, int64) (domain.NameAuction, error) {
	return f.auction, nil
}
func (f *nameAuctionFakeService) NameAuction(context.Context, int64) (domain.NameAuction, bool, error) {
	return f.auction, true, nil
}
func (f *nameAuctionFakeService) ListNameAuctions(context.Context, domain.NameAuctionKind, int) ([]domain.NameAuction, error) {
	return []domain.NameAuction{f.auction}, nil
}
func (f *nameAuctionFakeService) NameAuctionBids(context.Context, int64, int) ([]domain.NameAuctionBid, error) {
	return nil, nil
}

func TestAdminAPINameAuctionRoutesRequireToken(t *testing.T) {
	srv := &Server{token: "secret", svc: &nameAuctionFakeService{}}
	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/v1/name-auctions/open"},
		{http.MethodPost, "/v1/name-auctions/bid"},
		{http.MethodPost, "/v1/name-auctions/settle"},
		{http.MethodGet, "/v1/name-auctions"},
		{http.MethodGet, "/v1/name-auctions/7"},
		{http.MethodGet, "/v1/name-auctions/7/bids"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{}`))
		rec := httptest.NewRecorder()
		srv.routes().ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s status=%d, want 401", tc.method, tc.path, rec.Code)
		}
	}
}

func TestAdminAPIOpenNameAuctionForwards(t *testing.T) {
	svc := &nameAuctionFakeService{auction: domain.NameAuction{ID: 5, Kind: domain.NameAuctionKindUsername, Name: "durov", MinBidNanoton: 1000}}
	srv := &Server{token: "secret", svc: svc}
	req := httptest.NewRequest(http.MethodPost, "/v1/name-auctions/open", strings.NewReader(`{
		"kind":"username","name":"Durov","min_bid_nanoton":1000,"owner_address":"0:0000000000000000000000000000000000000000000000000000000000000000","duration_seconds":3600,"command_key":"c1"
	}`))
	req.Header.Set("Authorization", "Bearer secret")
	rec := httptest.NewRecorder()
	srv.routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"name":"durov"`) {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if svc.opened.Kind != domain.NameAuctionKindUsername || svc.opened.Name != "Durov" || svc.opened.MinBidNanoton != 1000 || svc.opened.Duration == 0 {
		t.Fatalf("forwarded request = %+v", svc.opened)
	}
}

func TestAdminAPINameAuctionUnavailable(t *testing.T) {
	srv := &Server{token: "secret", svc: fakeService{}}
	req := httptest.NewRequest(http.MethodGet, "/v1/name-auctions", nil)
	req.Header.Set("Authorization", "Bearer secret")
	rec := httptest.NewRecorder()
	srv.routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("status=%d, want 501", rec.Code)
	}
}
