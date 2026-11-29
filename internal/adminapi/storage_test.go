package adminapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"telesrv/internal/admin"
	"telesrv/internal/domain"
)

// storageCaptureService adds the optional storage-maintenance capability to the
// shared fakeService and records the purge request.
type storageCaptureService struct {
	fakeService
	report domain.StorageOrphanReport
	purged admin.PurgeStorageOrphansRequest
}

func (s *storageCaptureService) StorageOrphans(context.Context) (domain.StorageOrphanReport, error) {
	return s.report, nil
}

func (s *storageCaptureService) PurgeStorageOrphans(_ context.Context, req admin.PurgeStorageOrphansRequest) (admin.CommandResult, error) {
	s.purged = req
	return admin.CommandResult{
		CommandID: req.CommandID,
		Action:    "storage.purge_orphans",
		Status:    "completed",
		DryRun:    req.DryRun,
		Message:   "ok",
	}, nil
}

func TestAdminAPIStorageRoutesGatedByScope(t *testing.T) {
	svc := &storageCaptureService{report: domain.StorageOrphanReport{
		Backend:     "localfs",
		Supported:   true,
		OrphanCount: 2,
		Orphans:     []domain.StorageOrphan{{ObjectKey: "abc", SizeBytes: 10}},
	}}
	srv := &Server{
		token: "master",
		scoped: []ScopedToken{
			{Name: "reader", Token: "read-token", Permissions: []string{PermissionStorageRead}},
			{Name: "manager", Token: "manage-token", Permissions: []string{PermissionStorageManage}},
		},
		svc: svc,
	}

	// A storage.read token may read the orphan report.
	read := httptest.NewRequest(http.MethodGet, "/v1/storage/orphans", nil)
	read.Header.Set("Authorization", "Bearer read-token")
	readRec := httptest.NewRecorder()
	srv.routes().ServeHTTP(readRec, read)
	if readRec.Code != http.StatusOK || !strings.Contains(readRec.Body.String(), `"OrphanCount":2`) {
		t.Fatalf("orphan read status=%d body=%s", readRec.Code, readRec.Body.String())
	}

	// ...but may not purge.
	purgeBody := `{"command_id":"c1","actor":"op","reason":"cleanup","dry_run":true,"object_keys":["abc"]}`
	forbidden := httptest.NewRequest(http.MethodPost, "/v1/storage/purge", strings.NewReader(purgeBody))
	forbidden.Header.Set("Authorization", "Bearer read-token")
	forbiddenRec := httptest.NewRecorder()
	srv.routes().ServeHTTP(forbiddenRec, forbidden)
	if forbiddenRec.Code != http.StatusForbidden {
		t.Fatalf("purge with storage.read status=%d, want 403; body=%s", forbiddenRec.Code, forbiddenRec.Body.String())
	}

	// A storage.manage token may purge, and the request reaches the service.
	allowed := httptest.NewRequest(http.MethodPost, "/v1/storage/purge", strings.NewReader(purgeBody))
	allowed.Header.Set("Authorization", "Bearer manage-token")
	allowedRec := httptest.NewRecorder()
	srv.routes().ServeHTTP(allowedRec, allowed)
	if allowedRec.Code != http.StatusOK {
		t.Fatalf("purge with storage.manage status=%d body=%s", allowedRec.Code, allowedRec.Body.String())
	}
	if len(svc.purged.ObjectKeys) != 1 || svc.purged.ObjectKeys[0] != "abc" || !svc.purged.DryRun {
		t.Fatalf("purge request not forwarded: %+v", svc.purged)
	}
}

// A service that does not implement the optional storage capability answers 501
// rather than pretending the feature works.
func TestAdminAPIStorageNotConfigured(t *testing.T) {
	srv := &Server{token: "secret", svc: fakeService{}}
	req := httptest.NewRequest(http.MethodGet, "/v1/storage/orphans", nil)
	req.Header.Set("Authorization", "Bearer secret")
	rec := httptest.NewRecorder()
	srv.routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("status=%d, want 501; body=%s", rec.Code, rec.Body.String())
	}
}
