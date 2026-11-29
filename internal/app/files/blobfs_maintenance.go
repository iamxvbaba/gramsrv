package files

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// objectKeyFromBlobPath maps a path relative to the blob root to the object key
// it holds, or ok=false for anything that is not a permanent object (the
// upload_parts and _tmp staging trees, stray files, or a shard that does not
// match its key). It is the single place that knows the <aa>/<bb>/<key> and
// <root>/_/<key> layouts, so a walk never invents or deletes a non-object.
func objectKeyFromBlobPath(rel string) (key string, ok bool) {
	parts := strings.Split(rel, "/")
	switch len(parts) {
	case 2:
		if parts[0] == "_" && parts[1] != "" {
			return parts[1], true
		}
	case 3:
		if len(parts[0]) == 2 && len(parts[1]) == 2 {
			candidate := parts[2]
			if len(candidate) >= 4 && candidate[:2] == parts[0] && candidate[2:4] == parts[1] {
				return candidate, true
			}
		}
	}
	return "", false
}

// ListObjectKeys walks the permanent blob tree and returns every object key.
// The staging trees (upload_parts, _tmp) are ignored.
func (l *LocalFS) ListObjectKeys(ctx context.Context) ([]string, error) {
	var keys []string
	err := filepath.WalkDir(l.root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		rel, err := filepath.Rel(l.root, path)
		if err != nil {
			return err
		}
		key, ok := objectKeyFromBlobPath(filepath.ToSlash(rel))
		if !ok {
			return nil
		}
		keys = append(keys, key)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return keys, nil
}

// StatObject returns the size of one permanent object.
func (l *LocalFS) StatObject(_ context.Context, objectKey string) (int64, error) {
	info, err := os.Stat(l.pathFor(objectKey))
	if err != nil {
		return 0, err
	}
	return info.Size(), nil
}

// DeleteObject removes one permanent object. Any cached open handle is closed
// first so the unlink succeeds on Windows, where an open file cannot be removed.
func (l *LocalFS) DeleteObject(_ context.Context, objectKey string) error {
	l.mu.Lock()
	if blobFile, ok := l.openBlobFiles[objectKey]; ok {
		delete(l.openBlobFiles, objectKey)
		_ = blobFile.file.Close()
	}
	l.mu.Unlock()
	if err := os.Remove(l.pathFor(objectKey)); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("delete blob object %s: %w", objectKey, err)
	}
	return nil
}
