package files

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"telesrv/internal/domain"
)

func TestApplyContentPolicyBlocksOpaqueAndFakeHeaders(t *testing.T) {
	s := &Service{contentInspectSet: true, contentOpaquePolicy: "block", contentEncryptedPolicy: "log"}

	if err := s.enforceContentBytes(randomBytes(16<<10), "application/octet-stream"); !errors.Is(err, domain.ErrContentBlocked) {
		t.Fatalf("opaque upload err = %v, want ErrContentBlocked", err)
	}
	fake := append([]byte("PK\x03\x04"), randomBytes(16<<10)...)
	if err := s.enforceContentBytes(fake, "application/zip"); !errors.Is(err, domain.ErrContentBlocked) {
		t.Fatalf("fake header err = %v, want ErrContentBlocked", err)
	}
	if err := s.enforceContentBytes(realPNG(t), "image/png"); err != nil {
		t.Fatalf("real png err = %v, want nil", err)
	}
}

func TestApplyContentPolicyLogModeDoesNotBlock(t *testing.T) {
	s := &Service{contentInspectSet: true, contentOpaquePolicy: "log", contentEncryptedPolicy: "log"}
	if err := s.enforceContentBytes(randomBytes(16<<10), "application/octet-stream"); err != nil {
		t.Fatalf("log mode err = %v, want nil", err)
	}
}

func TestApplyContentPolicyAlwaysBlocksIndicator(t *testing.T) {
	s := &Service{contentInspectSet: true, contentOpaquePolicy: "off", contentEncryptedPolicy: "off"}
	data := append([]byte("ALICEU01"), randomBytes(9000)...)
	if err := s.enforceContentBytes(data, ""); !errors.Is(err, domain.ErrContentBlocked) {
		t.Fatalf("indicator err = %v, want ErrContentBlocked", err)
	}
}

func TestApplyContentPolicyDisabledByDefault(t *testing.T) {
	var s Service
	if err := s.enforceContentBytes(randomBytes(16<<10), "application/octet-stream"); err != nil {
		t.Fatalf("disabled err = %v, want nil", err)
	}
}

func TestCreateDocumentFromUploadBlocksOpaqueBeforeStoring(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	media := newFakeMediaStore()
	blobs, err := NewLocalFS(root)
	if err != nil {
		t.Fatalf("NewLocalFS: %v", err)
	}
	svc := NewService(media, blobs, 2, WithContentInspection("block", "log"), WithVideoThumbnailer(nil))
	junk := randomBytes(16 << 10)
	if _, err := svc.SaveFilePart(ctx, 10, 91, 0, junk); err != nil {
		t.Fatalf("SaveFilePart: %v", err)
	}
	_, err = svc.CreateDocumentFromUpload(ctx,
		domain.UploadedFileRef{OwnerUserID: 10, FileID: 91, Parts: 1},
		domain.DocumentSpec{MimeType: "application/octet-stream"})
	if !errors.Is(err, domain.ErrContentBlocked) {
		t.Fatalf("err = %v, want ErrContentBlocked", err)
	}
	// The ciphertext must not have reached the permanent blob store: only the
	// temporary upload_parts tree may exist.
	permanent := 0
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return relErr
		}
		if strings.HasPrefix(filepath.ToSlash(rel), "upload_parts/") {
			return nil
		}
		permanent++
		return nil
	})
	if err != nil {
		t.Fatalf("walk: %v", err)
	}
	if permanent != 0 {
		t.Fatalf("permanent blob files written for a blocked upload: %d", permanent)
	}
}

func TestStripImageTrailer(t *testing.T) {
	png := append(realPNG(t), []byte("evil trailing payload")...)
	stripped := stripImageTrailer(png)
	if got := InspectContent(stripped, "image/png", "a.png"); got.Verdict != ContentOK {
		t.Fatalf("stripped png verdict = %s", got.Verdict)
	}
	if len(stripped) >= len(png) {
		t.Fatalf("trailer was not stripped: %d >= %d", len(stripped), len(png))
	}
	jpeg := append(realJPEG(t), []byte("evil trailing payload")...)
	if got := len(stripImageTrailer(jpeg)); got >= len(jpeg) {
		t.Fatalf("jpeg trailer was not stripped: %d >= %d", got, len(jpeg))
	}
}
