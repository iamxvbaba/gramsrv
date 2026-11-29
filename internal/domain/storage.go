package domain

// StorageOrphan is one on-disk blob object (a localfs file) that no file_blobs
// row references. SizeBytes is read from the file itself.
type StorageOrphan struct {
	ObjectKey string
	SizeBytes int64
}

// StorageOrphanReport is the read-only result of reconciling the on-disk blob
// tree against the file_blobs reference set. Supported is false when the
// configured backend or store cannot enumerate objects; callers should then hide
// the feature rather than treat the empty report as "nothing to clean".
//
// Orphans is bounded by the caller's list limit; OrphanCount/OrphanBytes always
// describe the full scan. It never claims an object is safe to delete beyond
// having zero references at scan time.
type StorageOrphanReport struct {
	Backend         string
	Supported       bool
	OnDiskCount     int64
	ReferencedCount int64
	OrphanCount     int64
	OrphanBytes     int64
	Orphans         []StorageOrphan
	Truncated       bool
}

// PurgeStorageOrphansResult reports what a purge pass did. Deleted counts keys
// whose on-disk object was removed (or would be, in a dry run); Skipped counts
// keys a reference re-check saved; Failed counts keys that errored.
type PurgeStorageOrphansResult struct {
	Requested   int64
	Deleted     int64
	Skipped     int64
	Failed      int64
	FreedBytes  int64
	DeletedKeys []string
}
