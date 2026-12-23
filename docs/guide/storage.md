# Storage

`github.com/rodrigocelsius/go-nitro/modules/storage/v3` puts object storage behind one interface, `storage.Store`: buckets of
objects addressed by key, read by the app or handed to clients as expiring links.

| Driver | Module | When |
|--------|--------|------|
| `storage.NewDisk(root, baseURL, secret)` | `modules/storage/v3` (stdlib only) | One server: a directory per bucket on a volume, no extra process |
| `s3.New(s3.Config{…})` | `modules/storage/s3/v3` (minio-go) | AWS S3, Cloudflare R2, Backblaze B2, MinIO |

```go
st := storage.MustDisk("/data/objects", "https://api.example.com/files", os.Getenv("IDENTITY_SECRET"))
_ = st.EnsureBucket(ctx, "tenant-1")
_, err := st.Put(ctx, "tenant-1", "photos/a.jpg", r, size, storage.PutOptions{ContentType: "image/jpeg"})
link, err := st.URL(ctx, "tenant-1", "photos/a.jpg", 15*time.Minute)
```

Disk writes are atomic (temporary file + rename) and keys cannot leave their bucket (`storage.ValidKey`). Its links
carry an expiry and an HMAC signature; serve them with a route that streams the file from disk:

```go
app.Get("/files/:bucket/*key", func(c *nitro.Ctx) error {
    f, err := st.Resolve(c.Param("bucket"), c.Param("key"), c.Query("exp"), c.Query("sig"))
    if err != nil {
        return nitro.Err(404, "NOT_FOUND", "Not found.")
    }
    if f.ContentType != "" {
        c.SetHeader("Content-Type", f.ContentType)
    }
    return c.SendFile(f.Path)
})
```

Back the volume up with the database (or `rclone`/`restic` to another provider). Moving to S3 later only changes the
driver: copy the objects with `List` + `Get` + `Put`.

## One bucket, many logical buckets

When the provider hands out a single bucket with a key limited to it, wrap the store: each logical bucket becomes a
key prefix (`<bucket>/<key>`).

```go
st = storage.SingleBucket(s3store, os.Getenv("S3_BUCKET")) // EnsureBucket("tenant-1") only validates
```

## Public address for presigned links

Inside a cluster the app reaches S3 by an internal name (`http://minio:9000`), but a presigned link opens on the
user's device. `s3.Config{PublicEndpoint: "s3.example.com", PublicUseSSL: true}` signs links against the public host
(the signature covers it) and keeps every other call on `Endpoint`.
