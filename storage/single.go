package storage

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"
)

// SingleBucket keeps every logical bucket as a key prefix ("<bucket>/<key>")
// inside one physical bucket of inner. Use it when the provider hands out one
// bucket and a key limited to it (a PaaS "link a bucket" button, a scoped R2
// token) but the app thinks in buckets (one per tenant, one per purpose).
//
//	st = storage.SingleBucket(s3store, os.Getenv("S3_BUCKET"))
//
// Logical buckets always exist once the physical one does: EnsureBucket only
// validates the name and checks the physical bucket.
func SingleBucket(inner Store, bucket string) Store {
	return &single{inner: inner, bucket: bucket}
}

type single struct {
	inner  Store
	bucket string
}

func (s *single) key(bucket, key string) (string, error) {
	if !ValidBucket(bucket) {
		return "", fmt.Errorf("storage: invalid bucket %q", bucket)
	}
	if key == "" {
		return bucket + "/", nil
	}
	if !ValidKey(key) {
		return "", fmt.Errorf("storage: invalid key %q", key)
	}
	return bucket + "/" + key, nil
}

func (s *single) EnsureBucket(ctx context.Context, bucket string) error {
	if !ValidBucket(bucket) {
		return fmt.Errorf("storage: invalid bucket %q", bucket)
	}
	ok, err := s.inner.BucketExists(ctx, s.bucket)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("storage: bucket %q does not exist (create it at the provider)", s.bucket)
	}
	return nil
}

func (s *single) BucketExists(ctx context.Context, bucket string) (bool, error) {
	if !ValidBucket(bucket) {
		return false, nil
	}
	return s.inner.BucketExists(ctx, s.bucket)
}

func (s *single) Ping(ctx context.Context) error {
	ok, err := s.inner.BucketExists(ctx, s.bucket)
	if err == nil && !ok {
		err = fmt.Errorf("storage: bucket %q does not exist", s.bucket)
	}
	return err
}

func (s *single) Put(ctx context.Context, bucket, key string, r io.Reader, size int64, opt PutOptions) (int64, error) {
	k, err := s.key(bucket, key)
	if err != nil || key == "" {
		return 0, fmt.Errorf("storage: invalid key %q", key)
	}
	return s.inner.Put(ctx, s.bucket, k, r, size, opt)
}

func (s *single) Get(ctx context.Context, bucket, key string) (io.ReadCloser, int64, error) {
	k, err := s.key(bucket, key)
	if err != nil || key == "" {
		return nil, 0, ErrNotFound
	}
	return s.inner.Get(ctx, s.bucket, k)
}

func (s *single) Delete(ctx context.Context, bucket, key string) error {
	k, err := s.key(bucket, key)
	if err != nil || key == "" {
		return fmt.Errorf("storage: invalid key %q", key)
	}
	return s.inner.Delete(ctx, s.bucket, k)
}

func (s *single) Exists(ctx context.Context, bucket, key string) (bool, error) {
	k, err := s.key(bucket, key)
	if err != nil || key == "" {
		return false, err
	}
	return s.inner.Exists(ctx, s.bucket, k)
}

func (s *single) List(ctx context.Context, bucket, prefix string) ([]Object, error) {
	base, err := s.key(bucket, "")
	if err != nil {
		return nil, err
	}
	l, err := s.inner.List(ctx, s.bucket, base+prefix)
	if err != nil {
		return nil, err
	}
	for i := range l {
		l[i].Key = strings.TrimPrefix(l[i].Key, base)
	}
	return l, nil
}

func (s *single) URL(ctx context.Context, bucket, key string, ttl time.Duration) (string, error) {
	k, err := s.key(bucket, key)
	if err != nil || key == "" {
		return "", fmt.Errorf("storage: invalid key %q", key)
	}
	return s.inner.URL(ctx, s.bucket, k, ttl)
}
