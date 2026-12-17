package files

import (
	"context"
	"fmt"
	"time"

	"github.com/minio/minio-go/v7"
)

// ListObjectKeys streams every object key in the bucket. Object keys are bare
// content hashes, so a full recursive listing is the only way to reconcile the
// bucket against file_blobs.
func (s *S3FS) ListObjectKeys(ctx context.Context) ([]string, error) {
	var keys []string
	for object := range s.client.ListObjects(ctx, s.bucket, minio.ListObjectsOptions{Recursive: true}) {
		if object.Err != nil {
			return nil, fmt.Errorf("list s3 objects: %w", object.Err)
		}
		keys = append(keys, object.Key)
	}
	return keys, nil
}

// StatObject returns one object's size and last-write time.
func (s *S3FS) StatObject(ctx context.Context, objectKey string) (int64, time.Time, error) {
	if !validBlobObjectKey(objectKey) {
		return 0, time.Time{}, fmt.Errorf("invalid blob object key %q", objectKey)
	}
	info, err := s.client.StatObject(ctx, s.bucket, objectKey, minio.StatObjectOptions{})
	if err != nil {
		return 0, time.Time{}, err
	}
	return info.Size, info.LastModified, nil
}

// ObjectPutWithin reports whether this process recently completed a PutReader
// for the key, even if the content-addressed bytes were already present.
func (s *S3FS) ObjectPutWithin(objectKey string, maxAge time.Duration) bool {
	return s.recentPuts.within(objectKey, maxAge)
}

// DeleteObject removes one object. Callers must first prove no live file_blobs
// row references the key.
func (s *S3FS) DeleteObject(ctx context.Context, objectKey string) error {
	if !validBlobObjectKey(objectKey) {
		return fmt.Errorf("invalid blob object key %q", objectKey)
	}
	return s.Delete(ctx, objectKey)
}
