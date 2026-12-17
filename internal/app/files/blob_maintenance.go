package files

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"telesrv/internal/domain"
)

// orphanPurgeMinAge is how long an on-disk object must have existed before the
// purge will remove it. blobs.Put writes the bytes before PutFileBlob inserts the
// referencing row, so an object newer than this may still be mid-upload; skipping
// it avoids deleting a live object and leaving a dangling file_blobs row.
const orphanPurgeMinAge = time.Hour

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
	// StatObject returns one object's size in bytes and last-write time. The
	// modification time lets the purge skip objects recent enough that an
	// in-flight upload may not yet have written its file_blobs row.
	StatObject(ctx context.Context, objectKey string) (size int64, modTime time.Time, err error)
	// DeleteObject removes one object's bytes. Callers must first prove no
	// file_blobs row references the key.
	DeleteObject(ctx context.Context, objectKey string) error
}

// recentBlobPuts records successful PutReader calls in this process so a
// content-addressed object reused by an in-flight upload is treated as fresh
// even when its stored bytes predate the upload (and thus its mtime does not
// change on dedup).
type recentBlobPuts struct {
	mu sync.Mutex
	at map[string]time.Time
}

func (r *recentBlobPuts) mark(objectKey string) {
	if objectKey == "" {
		return
	}
	now := time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.at == nil {
		r.at = make(map[string]time.Time)
	}
	if len(r.at) > 4096 {
		for key, at := range r.at {
			if now.Sub(at) >= orphanPurgeMinAge {
				delete(r.at, key)
			}
		}
	}
	r.at[objectKey] = now
}

func (r *recentBlobPuts) within(objectKey string, maxAge time.Duration) bool {
	if objectKey == "" || maxAge <= 0 {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	at, ok := r.at[objectKey]
	return ok && time.Since(at) < maxAge
}

// blobRecentPutChecker lets the service treat a just-completed content-
// addressed PutReader as fresh even if the object itself is old.
type blobRecentPutChecker interface {
	ObjectPutWithin(objectKey string, maxAge time.Duration) bool
}

func blobObjectFresh(blobs any, objectKey string, modTime time.Time) bool {
	if !modTime.IsZero() && time.Since(modTime) < orphanPurgeMinAge {
		return true
	}
	if checker, ok := blobs.(blobRecentPutChecker); ok && checker.ObjectPutWithin(objectKey, orphanPurgeMinAge) {
		return true
	}
	return false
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
// reference set and returns the objects with no reference. Objects younger than
// orphanPurgeMinAge are excluded so the report matches what the purge can
// actually reclaim. Read-only: it never deletes or writes anything. maxObjects
// bounds the returned list (0 uses a default); the counts always describe the
// full scan.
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
		size, modTime, statErr := maintenance.StatObject(ctx, key)
		if statErr != nil {
			continue
		}
		// An object younger than the purge floor may still be mid-upload (the
		// bytes are written before the file_blobs row), so it is not reclaimable
		// yet and must not be advertised as an orphan the operator can delete.
		if blobObjectFresh(s.blobs, key, modTime) {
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
		// Only canonical content-addressed keys are eligible. A crafted or
		// mistyped key (a traversal fragment, a location key) is neither
		// counted nor deleted.
		if !validBlobObjectKey(key) {
			result.Failed++
			continue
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
		size, modTime, statErr := maintenance.StatObject(ctx, key)
		if statErr != nil {
			result.Failed++
			continue
		}
		// Skip objects young enough (or just reused by a deduplicating PutReader)
		// that an in-flight upload may not have written its file_blobs row yet.
		if blobObjectFresh(s.blobs, key, modTime) {
			result.Skipped++
			continue
		}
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
