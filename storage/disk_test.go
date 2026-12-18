package storage

import (
	"context"
	"io"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestDisk(t *testing.T) {
	ctx := context.Background()
	d, err := NewDisk(t.TempDir(), "https://api.test/files/", strings.Repeat("k", 32))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Put(ctx, "tenant-a", "x.txt", strings.NewReader("x"), 1, PutOptions{}); err != ErrNotFound {
		t.Fatalf("put without bucket: %v", err)
	}
	if err := d.EnsureBucket(ctx, "tenant-a"); err != nil {
		t.Fatal(err)
	}
	if err := d.EnsureBucket(ctx, "Tenant_A"); err == nil {
		t.Fatal("invalid bucket accepted")
	}
	n, err := d.Put(ctx, "tenant-a", "fotos/a b.jpg", strings.NewReader("imagem"), -1, PutOptions{ContentType: "image/jpeg", CacheControl: "private"})
	if err != nil || n != 6 {
		t.Fatalf("put: %d %v", n, err)
	}
	_, _ = d.Put(ctx, "tenant-a", "docs/z.pdf", strings.NewReader("pdf"), 3, PutOptions{})
	for _, bad := range []string{"../x", "/etc/passwd", "a/../../b", "a//b", ".nitro-meta/x", `a\b`, ""} {
		if _, err := d.Put(ctx, "tenant-a", bad, strings.NewReader("x"), 1, PutOptions{}); err == nil {
			t.Errorf("key %q accepted", bad)
		}
	}
	r, size, err := d.Get(ctx, "tenant-a", "fotos/a b.jpg")
	if err != nil || size != 6 {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(r)
	r.Close()
	if string(b) != "imagem" {
		t.Fatalf("%q", b)
	}
	if _, _, err := d.Get(ctx, "tenant-a", "nada"); err != ErrNotFound {
		t.Fatalf("missing: %v", err)
	}
	l, err := d.List(ctx, "tenant-a", "fotos/")
	if err != nil || len(l) != 1 || l[0].Key != "fotos/a b.jpg" {
		t.Fatalf("list: %v %v", l, err)
	}
	if all, _ := d.List(ctx, "tenant-a", ""); len(all) != 2 {
		t.Fatalf("list all (temp and meta files hidden): %v", all)
	}

	link, err := d.URL(ctx, "tenant-a", "fotos/a b.jpg", time.Minute)
	if err != nil || !strings.HasPrefix(link, "https://api.test/files/tenant-a/fotos/a%20b.jpg?exp=") {
		t.Fatalf("url: %s %v", link, err)
	}
	u, _ := url.Parse(link)
	key := strings.TrimPrefix(u.Path, "/files/tenant-a/")
	s, err := d.Resolve("tenant-a", key, u.Query().Get("exp"), u.Query().Get("sig"))
	if err != nil || s.ContentType != "image/jpeg" || s.CacheControl != "private" {
		t.Fatalf("resolve: %+v %v", s, err)
	}
	if _, err := d.Resolve("tenant-a", "docs/z.pdf", u.Query().Get("exp"), u.Query().Get("sig")); err != ErrBadLink {
		t.Fatal("signature of another key accepted")
	}
	if _, err := d.Resolve("tenant-b", key, u.Query().Get("exp"), u.Query().Get("sig")); err != ErrBadLink {
		t.Fatal("another bucket accepted")
	}
	d.now = func() time.Time { return time.Now().Add(2 * time.Minute) }
	if _, err := d.Resolve("tenant-a", key, u.Query().Get("exp"), u.Query().Get("sig")); err != ErrBadLink {
		t.Fatal("expired link accepted")
	}
	if err := d.Delete(ctx, "tenant-a", "fotos/a b.jpg"); err != nil {
		t.Fatal(err)
	}
	if ok, _ := d.Exists(ctx, "tenant-a", "fotos/a b.jpg"); ok {
		t.Fatal("not deleted")
	}
	if err := d.Delete(ctx, "tenant-a", "fotos/a b.jpg"); err != nil {
		t.Fatal("deleting twice must not fail")
	}
	if _, err := NewDisk(t.TempDir(), "", "short"); err == nil {
		t.Fatal("short secret accepted")
	}
}
