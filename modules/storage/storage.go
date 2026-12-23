// Package storage is object storage behind one interface: buckets of objects
// addressed by key, read by the app or handed to clients as expiring links.
//
// Drivers:
//
//   - Disk (this package): a directory per bucket on a local volume, links
//     signed with HMAC and served by the app (Disk.Resolve + Ctx.SendFile).
//     No extra process: the right choice for a single small server.
//
//   - storage/s3: any S3-compatible service (AWS, Cloudflare R2, Backblaze B2,
//     MinIO), links presigned by the service.
//
//     var st storage.Store = storage.MustDisk("/data/objects", "https://api.example.com/files", secret)
//     _ = st.EnsureBucket(ctx, "tenant-1")
//     _, _ = st.Put(ctx, "tenant-1", "photos/a.jpg", r, size, storage.PutOptions{ContentType: "image/jpeg"})
//     url, _ := st.URL(ctx, "tenant-1", "photos/a.jpg", 15*time.Minute)
package storage

import (
	"context"
	"errors"
	"io"
	"regexp"
	"strings"
	"time"
)

// ErrNotFound is returned for a missing object or bucket.
var ErrNotFound = errors.New("storage: not found")

// Object is a listed object.
type Object struct {
	Key  string
	Size int64
}

// PutOptions are stored with the object and sent back when it is served.
type PutOptions struct {
	ContentType  string
	CacheControl string
}

// Store is implemented by every driver.
type Store interface {
	// EnsureBucket creates the bucket if missing (idempotent, safe across replicas).
	EnsureBucket(ctx context.Context, bucket string) error
	BucketExists(ctx context.Context, bucket string) (bool, error)
	// Ping checks the driver is reachable (health checks).
	Ping(ctx context.Context) error
	// Put writes the object (replacing it); size -1 when unknown. Returns the bytes written.
	Put(ctx context.Context, bucket, key string, r io.Reader, size int64, opt PutOptions) (int64, error)
	// Get opens the object for reading (the caller closes it) and returns its size.
	Get(ctx context.Context, bucket, key string) (io.ReadCloser, int64, error)
	// Delete removes the object; a missing object is not an error.
	Delete(ctx context.Context, bucket, key string) error
	Exists(ctx context.Context, bucket, key string) (bool, error)
	// List returns every object whose key starts with prefix (recursive).
	List(ctx context.Context, bucket, prefix string) ([]Object, error)
	// URL returns a link that reads the object until ttl passes.
	URL(ctx context.Context, bucket, key string, ttl time.Duration) (string, error)
}

var reBucket = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$`)

// ValidBucket follows the S3 rules: 3 to 63 lowercase letters, digits and hyphens.
func ValidBucket(name string) bool { return reBucket.MatchString(name) }

// ValidKey rejects empty keys, absolute paths, "..", backslashes and control
// characters, so a key can never leave its bucket on disk.
func ValidKey(key string) bool {
	if key == "" || len(key) > 1024 || strings.HasPrefix(key, "/") || strings.Contains(key, `\`) {
		return false
	}
	for _, part := range strings.Split(key, "/") {
		if part == "" || part == "." || part == ".." || strings.HasPrefix(part, ".nitro") {
			return false
		}
	}
	for _, r := range key {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// ReadAll reads a whole object, refusing objects larger than max bytes.
func ReadAll(ctx context.Context, s Store, bucket, key string, max int64) ([]byte, error) {
	r, n, err := s.Get(ctx, bucket, key)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	if n > max {
		return nil, errors.New("storage: object larger than the limit")
	}
	return io.ReadAll(io.LimitReader(r, max))
}
