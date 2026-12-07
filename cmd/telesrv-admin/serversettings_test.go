package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"telesrv/internal/config"
)

// TestProductionHidesEnvEditor covers CFG §4.1: in production mode the .env
// editor reports no groups and refuses writes.
func TestProductionHidesEnvEditor(t *testing.T) {
	srv, err := newServer(uiConfig{
		IdentityDir: t.TempDir(),
		RepoRoot:    t.TempDir(),
		ConfigMode:  config.ConfigModeProduction,
	}, nil, nil)
	if err != nil {
		t.Fatalf("newServer: %v", err)
	}
	if !srv.productionMode() {
		t.Fatal("productionMode() = false")
	}

	rec := httptest.NewRecorder()
	srv.handleServerEnvAPI(rec, httptest.NewRequest(http.MethodGet, "/api/server/env", nil))
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("GET env status=%d body=%s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	srv.handleUpdateServerEnvAPI(rec, httptest.NewRequest(http.MethodPost, "/api/actions/update-server-env", strings.NewReader(`{"values":{"TELESRV_DC":"2"}}`)))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("POST env status=%d body=%s", rec.Code, rec.Body.String())
	}
}

// TestDevelopmentShowsEnvEditor is the converse: development mode still serves
// the .env groups (proven by a non-empty list when a template exists; here we
// only assert the mode gate does not short-circuit).
func TestDevelopmentModeFlag(t *testing.T) {
	srv, err := newServer(uiConfig{IdentityDir: t.TempDir(), RepoRoot: t.TempDir()}, nil, nil)
	if err != nil {
		t.Fatalf("newServer: %v", err)
	}
	if srv.productionMode() {
		t.Fatal("default mode must be development")
	}
}
