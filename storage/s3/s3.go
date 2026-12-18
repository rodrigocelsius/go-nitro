// Package s3 is the storage.Store driver for S3-compatible services (AWS S3,
// Cloudflare R2, Backblaze B2, MinIO), on minio-go.
//
//	st, err := s3.New(s3.Config{Endpoint: "s3.example.com", AccessKey: k, SecretKey: s, UseSSL: true})
package s3

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"github.com/rodrigocelsius/go-nitro/storage/v2"
)

// Config of the service.
type Config struct {
	Endpoint  string // host[:port], without scheme
	AccessKey string
	SecretKey string
	UseSSL    bool
	Region    string // optional
}

// Store talks to the service.
type Store struct{ cli *minio.Client }

var _ storage.Store = (*Store)(nil)

// New builds the client (no network call).
func New(c Config) (*Store, error) {
	cli, err := minio.New(c.Endpoint, &minio.Options{
		Creds:  credentials.NewStaticV4(c.AccessKey, c.SecretKey, ""),
		Secure: c.UseSSL,
		Region: c.Region,
	})
	if err != nil {
		return nil, fmt.Errorf("storage/s3: %w", err)
	}
	return &Store{cli: cli}, nil
}

// Client exposes minio-go for what the interface does not cover.
func (s *Store) Client() *minio.Client { return s.cli }

func notFound(err error) bool {
	r := minio.ToErrorResponse(err)
	return r.Code == "NoSuchKey" || r.Code == "NoSuchBucket" || r.StatusCode == 404
}

func (s *Store) EnsureBucket(ctx context.Context, bucket string) error {
	if !storage.ValidBucket(bucket) {
		return fmt.Errorf("storage/s3: invalid bucket %q", bucket)
	}
	ok, err := s.cli.BucketExists(ctx, bucket)
	if err != nil {
		return fmt.Errorf("storage/s3: bucket: %w", err)
	}
	if ok {
		return nil
	}
	if err := s.cli.MakeBucket(ctx, bucket, minio.MakeBucketOptions{}); err != nil {
		// Another replica may have created it between the check and the call.
		if r := minio.ToErrorResponse(err); r.Code == "BucketAlreadyOwnedByYou" || r.Code == "BucketAlreadyExists" {
			return nil
		}
		return fmt.Errorf("storage/s3: create bucket: %w", err)
	}
	return nil
}

func (s *Store) BucketExists(ctx context.Context, bucket string) (bool, error) {
	return s.cli.BucketExists(ctx, bucket)
}

func (s *Store) Ping(ctx context.Context) error {
	_, err := s.cli.ListBuckets(ctx)
	return err
}

func (s *Store) Put(ctx context.Context, bucket, key string, r io.Reader, size int64, opt storage.PutOptions) (int64, error) {
	if !storage.ValidKey(key) {
		return 0, fmt.Errorf("storage/s3: invalid key %q", key)
	}
	info, err := s.cli.PutObject(ctx, bucket, key, r, size, minio.PutObjectOptions{ContentType: opt.ContentType, CacheControl: opt.CacheControl})
	if err != nil {
		if notFound(err) {
			return 0, storage.ErrNotFound
		}
		return 0, fmt.Errorf("storage/s3: put %s: %w", key, err)
	}
	return info.Size, nil
}

func (s *Store) Get(ctx context.Context, bucket, key string) (io.ReadCloser, int64, error) {
	o, err := s.cli.GetObject(ctx, bucket, key, minio.GetObjectOptions{})
	if err != nil {
		return nil, 0, fmt.Errorf("storage/s3: get %s: %w", key, err)
	}
	st, err := o.Stat()
	if err != nil {
		_ = o.Close()
		if notFound(err) {
			return nil, 0, storage.ErrNotFound
		}
		return nil, 0, fmt.Errorf("storage/s3: get %s: %w", key, err)
	}
	return o, st.Size, nil
}

func (s *Store) Delete(ctx context.Context, bucket, key string) error {
	if err := s.cli.RemoveObject(ctx, bucket, key, minio.RemoveObjectOptions{}); err != nil && !notFound(err) {
		return fmt.Errorf("storage/s3: delete %s: %w", key, err)
	}
	return nil
}

func (s *Store) Exists(ctx context.Context, bucket, key string) (bool, error) {
	_, err := s.cli.StatObject(ctx, bucket, key, minio.StatObjectOptions{})
	if err == nil {
		return true, nil
	}
	if notFound(err) {
		return false, nil
	}
	return false, fmt.Errorf("storage/s3: stat %s: %w", key, err)
}

func (s *Store) List(ctx context.Context, bucket, prefix string) ([]storage.Object, error) {
	var out []storage.Object
	for o := range s.cli.ListObjects(ctx, bucket, minio.ListObjectsOptions{Prefix: prefix, Recursive: true}) {
		if o.Err != nil {
			if notFound(o.Err) {
				return nil, storage.ErrNotFound
			}
			return nil, fmt.Errorf("storage/s3: list: %w", o.Err)
		}
		out = append(out, storage.Object{Key: o.Key, Size: o.Size})
	}
	return out, nil
}

// URL presigns a GET (S3 allows at most 7 days).
func (s *Store) URL(ctx context.Context, bucket, key string, ttl time.Duration) (string, error) {
	u, err := s.cli.PresignedGetObject(ctx, bucket, key, ttl, nil)
	if err != nil {
		return "", fmt.Errorf("storage/s3: presign %s: %w", key, err)
	}
	return u.String(), nil
}
