package storage

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Disk stores each bucket as a directory under Root. Writes go to a temporary
// file renamed into place (readers never see half an object); content type and
// cache control live in a sidecar under .nitro-meta. Links point at BaseURL
// and carry an expiry and an HMAC signature that Resolve checks.
type Disk struct {
	root    string
	baseURL string
	key     []byte
	now     func() time.Time
}

const metaDir = ".nitro-meta"

// NewDisk stores under root (created if missing). baseURL is the public prefix
// of the app route that serves links (e.g. "https://api.example.com/files");
// secret (32+ bytes) signs them.
func NewDisk(root, baseURL, secret string) (*Disk, error) {
	if len(secret) < 32 {
		return nil, errors.New("storage: disk secret too short (minimum 32 bytes)")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(abs, 0o750); err != nil {
		return nil, fmt.Errorf("storage: %w", err)
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("nitro-storage-disk"))
	return &Disk{root: abs, baseURL: strings.TrimRight(baseURL, "/"), key: mac.Sum(nil), now: time.Now}, nil
}

// MustDisk is NewDisk that panics (wiring in main).
func MustDisk(root, baseURL, secret string) *Disk {
	d, err := NewDisk(root, baseURL, secret)
	if err != nil {
		panic(err)
	}
	return d
}

var _ Store = (*Disk)(nil)

func (d *Disk) path(bucket, key string) (string, error) {
	if !ValidBucket(bucket) {
		return "", fmt.Errorf("storage: invalid bucket %q", bucket)
	}
	if key == "" {
		return filepath.Join(d.root, bucket), nil
	}
	if !ValidKey(key) {
		return "", fmt.Errorf("storage: invalid key %q", key)
	}
	return filepath.Join(d.root, bucket, filepath.FromSlash(key)), nil
}

func (d *Disk) metaPath(bucket, key string) string {
	return filepath.Join(d.root, metaDir, bucket, filepath.FromSlash(key)+".json")
}

func (d *Disk) EnsureBucket(_ context.Context, bucket string) error {
	p, err := d.path(bucket, "")
	if err != nil {
		return err
	}
	return os.MkdirAll(p, 0o750)
}

func (d *Disk) BucketExists(_ context.Context, bucket string) (bool, error) {
	p, err := d.path(bucket, "")
	if err != nil {
		return false, err
	}
	st, err := os.Stat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil && st.IsDir(), err
}

func (d *Disk) Ping(context.Context) error {
	_, err := os.Stat(d.root)
	return err
}

func (d *Disk) Put(ctx context.Context, bucket, key string, r io.Reader, _ int64, opt PutOptions) (int64, error) {
	p, err := d.path(bucket, key)
	if err != nil {
		return 0, err
	}
	if ok, err := d.BucketExists(ctx, bucket); err != nil || !ok {
		return 0, ErrNotFound
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		return 0, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), ".nitro-put-*")
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(tmp, r)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
		return 0, err
	}
	if err := os.Rename(tmp.Name(), p); err != nil {
		_ = os.Remove(tmp.Name())
		return 0, err
	}
	mp := d.metaPath(bucket, key)
	if opt.ContentType != "" || opt.CacheControl != "" {
		if err := os.MkdirAll(filepath.Dir(mp), 0o750); err == nil {
			b, _ := json.Marshal(opt)
			_ = os.WriteFile(mp, b, 0o640) // #nosec G306 -- group-readable like the objects, for backup agents
		}
	} else {
		_ = os.Remove(mp)
	}
	return n, nil
}

func (d *Disk) Get(_ context.Context, bucket, key string) (io.ReadCloser, int64, error) {
	p, err := d.path(bucket, key)
	if err != nil {
		return nil, 0, err
	}
	f, err := os.Open(p) // #nosec G304 -- p comes from d.path, which rejects anything outside the root
	if errors.Is(err, fs.ErrNotExist) {
		return nil, 0, ErrNotFound
	}
	if err != nil {
		return nil, 0, err
	}
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		_ = f.Close()
		return nil, 0, ErrNotFound
	}
	return f, st.Size(), nil
}

func (d *Disk) Delete(_ context.Context, bucket, key string) error {
	p, err := d.path(bucket, key)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	_ = os.Remove(d.metaPath(bucket, key))
	return nil
}

func (d *Disk) Exists(_ context.Context, bucket, key string) (bool, error) {
	p, err := d.path(bucket, key)
	if err != nil {
		return false, err
	}
	st, err := os.Stat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil && !st.IsDir(), err
}

func (d *Disk) List(_ context.Context, bucket, prefix string) ([]Object, error) {
	base, err := d.path(bucket, "")
	if err != nil {
		return nil, err
	}
	var out []Object
	err = filepath.WalkDir(base, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) && p == base {
				return ErrNotFound
			}
			return err
		}
		if e.IsDir() || strings.HasPrefix(e.Name(), ".nitro") {
			return nil
		}
		rel, _ := filepath.Rel(base, p)
		k := filepath.ToSlash(rel)
		if !strings.HasPrefix(k, prefix) {
			return nil
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		out = append(out, Object{Key: k, Size: info.Size()})
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, err
}

func (d *Disk) sign(bucket, key string, exp int64) string {
	m := hmac.New(sha256.New, d.key)
	fmt.Fprintf(m, "%s\n%s\n%d", bucket, key, exp)
	return hex.EncodeToString(m.Sum(nil))
}

// URL returns BaseURL/<bucket>/<key>?exp=<unix>&sig=<hmac>.
func (d *Disk) URL(_ context.Context, bucket, key string, ttl time.Duration) (string, error) {
	if _, err := d.path(bucket, key); err != nil {
		return "", err
	}
	exp := d.now().Add(ttl).Unix()
	parts := strings.Split(key, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return fmt.Sprintf("%s/%s/%s?exp=%d&sig=%s", d.baseURL, bucket, strings.Join(parts, "/"), exp, d.sign(bucket, key, exp)), nil
}

// Served is what the app route needs to answer a link.
type Served struct {
	Path         string // file to send (Ctx.SendFile streams it from disk)
	ContentType  string // empty: let the server guess from the extension
	CacheControl string
}

// ErrBadLink is returned by Resolve for an expired, altered or unknown link.
var ErrBadLink = errors.New("storage: invalid or expired link")

// Resolve checks a link made by URL (bucket and key from the path, exp and sig
// from the query) and returns the file to serve. Answer 404 on any error.
//
//	app.Get("/files/:bucket/*key", func(c *nitro.Ctx) error {
//	    f, err := disk.Resolve(c.Param("bucket"), c.Param("key"), c.Query("exp"), c.Query("sig"))
//	    if err != nil {
//	        return nitro.Err(404, "NOT_FOUND", "Not found.")
//	    }
//	    if f.ContentType != "" { c.SetHeader("Content-Type", f.ContentType) }
//	    return c.SendFile(f.Path)
//	})
func (d *Disk) Resolve(bucket, key, exp, sig string) (Served, error) {
	p, err := d.path(bucket, key)
	if err != nil || key == "" {
		return Served{}, ErrBadLink
	}
	e, err := strconv.ParseInt(exp, 10, 64)
	if err != nil || d.now().Unix() > e {
		return Served{}, ErrBadLink
	}
	if !hmac.Equal([]byte(sig), []byte(d.sign(bucket, key, e))) {
		return Served{}, ErrBadLink
	}
	if st, err := os.Stat(p); err != nil || st.IsDir() {
		return Served{}, ErrBadLink
	}
	s := Served{Path: p}
	if b, err := os.ReadFile(d.metaPath(bucket, key)); err == nil {
		var o PutOptions
		if json.Unmarshal(b, &o) == nil {
			s.ContentType, s.CacheControl = o.ContentType, o.CacheControl
		}
	}
	return s, nil
}
