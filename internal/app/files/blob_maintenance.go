package files

import (
	"context"
	"errors"
	"fmt"

	"telesrv/internal/domain"
)

// ErrBlobMaintenanceUnsupported reports a store/backend that cannot enumerate
// or delete permanent objects (for example an S3 backend with no listing, or a
// non-PostgreSQL media store). The orphan feature is hidden rather than shown
// as "nothing to clean".
var ErrBlobMaintenanceUnsupported = errors.New("blob backend does not support storage maintenance")

// BlobMaintenanceBackend is the optional capability behind the read-only orphan
// report and the storage.manage purge. It is deliberately separate from
// BlobBackend so the many read/write test doubles do not have to implement it.
type BlobMaintenanceBackend interface {
	// ListObjectKeys returns every permanent on-disk object key.
	ListObjectKeys(ctx context.Context) ([]string, error)
	// StatObject returns one object's size in bytes.
	StatObject(ctx context.Context, objectKey string) (int64, error)
	// DeleteObject removes one object's bytes. Callers must first prove no
	// file_blobs row references the key.
	DeleteObject(ctx context.Context, objectKey string) error
}

// blobReferenceLister / blobReferenceChecker are implemented by the PostgreSQL
// media store. They are optional so the in-memory store and test doubles stay
// untouched; a store that does not implement them reports the feature as
// unsupported.
type blobReferenceLister interface {
	ListFileBlobObjectKeys(ctx context.Context, backend domain.MediaBackend) ([]string, error)
}

type blobReferenceChecker interface {
	CountFileBlobReferences(ctx context.Context, backend domain.MediaBackend, objectKey string) (int64, error)
}

// StorageOrphanReport reconciles the on-disk blob tree against the file_blobs
// reference set and returns the objects with no reference. Read-only: it never
// deletes or writes anything. maxObjects bounds the returned list (0 uses a
// default); the counts always describe the full scan.
func (s *Service) StorageOrphanReport(ctx context.Context, maxObjects int) (domain.StorageOrphanReport, error) {
	backend := domain.MediaBackend(s.blobs.Name())
	report := domain.StorageOrphanReport{Backend: string(backend)}
	maintenance, ok := s.blobs.(BlobMaintenanceBackend)
	if !ok {
		return report, ErrBlobMaintenanceUnsupported
	}
	lister, ok := s.media.(blobReferenceLister)
	if !ok {
		return report, ErrBlobMaintenanceUnsupported
	}
	report.Supported = true

	referenced, err := lister.ListFileBlobObjectKeys(ctx, backend)
	if err != nil {
		return report, fmt.Errorf("list referenced object keys: %w", err)
	}
	known := make(map[string]struct{}, len(referenced))
	for _, key := range referenced {
		known[key] = struct{}{}
	}
	report.ReferencedCount = int64(len(known))

	keys, err := maintenance.ListObjectKeys(ctx)
	if err != nil {
		if errors.Is(err, ErrBlobMaintenanceUnsupported) {
			report.Supported = false
			return report, nil
		}
		return report, fmt.Errorf("list on-disk object keys: %w", err)
	}
	report.OnDiskCount = int64(len(keys))

	if maxObjects <= 0 {
		maxObjects = 1000
	}
	for _, key := range keys {
		if _, ok := known[key]; ok {
			continue
		}
		size, statErr := maintenance.StatObject(ctx, key)
		if statErr != nil {
			continue
		}
		report.OrphanCount++
		report.OrphanBytes += size
		if len(report.Orphans) < maxObjects {
			report.Orphans = append(report.Orphans, domain.StorageOrphan{ObjectKey: key, SizeBytes: size})
		} else {
			report.Truncated = true
		}
	}
	return report, nil
}

// PurgeStorageOrphans deletes the given on-disk objects after re-checking, per
// key, that no file_blobs row references it. It removes only local disk bytes;
// it never writes the database. When dryRun is true nothing is removed. batchSize
// bounds how many keys one call processes (0 uses a default, capped at 1000).
//
// The re-check happens immediately before each delete, so a reference that
// appeared since the report saves the object (counted as Skipped). The check and
// the delete are not one atomic step, so a reference added in the tiny window
// between them is not covered -- the report and the purge therefore only ever
// touch objects that had zero references at the moment they were examined.
func (s *Service) PurgeStorageOrphans(ctx context.Context, objectKeys []string, dryRun bool, batchSize int) (domain.PurgeStorageOrphansResult, error) {
	result := domain.PurgeStorageOrphansResult{Requested: int64(len(objectKeys))}
	backend := domain.MediaBackend(s.blobs.Name())
	maintenance, ok := s.blobs.(BlobMaintenanceBackend)
	if !ok {
		return result, ErrBlobMaintenanceUnsupported
	}
	checker, ok := s.media.(blobReferenceChecker)
	if !ok {
		return result, ErrBlobMaintenanceUnsupported
	}
	if batchSize <= 0 {
		batchSize = 100
	}
	if batchSize > 1000 {
		batchSize = 1000
	}
	processed := 0
	for _, key := range objectKeys {
		if processed >= batchSize {
			break
		}
		processed++
		select {
		case <-ctx.Done():
			return result, ctx.Err()
		default:
		}
		refs, err := checker.CountFileBlobReferences(ctx, backend, key)
		if err != nil {
			result.Failed++
			continue
		}
		if refs > 0 {
			result.Skipped++
			continue
		}
		size, _ := maintenance.StatObject(ctx, key)
		if !dryRun {
			if err := maintenance.DeleteObject(ctx, key); err != nil {
				result.Failed++
				continue
			}
		}
		result.Deleted++
		result.FreedBytes += size
		if len(result.DeletedKeys) < 200 {
			result.DeletedKeys = append(result.DeletedKeys, key)
		}
	}
	return result, nil
}
