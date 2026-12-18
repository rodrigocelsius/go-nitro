package storage

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestSingleBucket(t *testing.T) {
	ctx := context.Background()
	d, err := NewDisk(t.TempDir(), "https://api.test/files", strings.Repeat("k", 32))
	if err != nil {
		t.Fatal(err)
	}
	st := SingleBucket(d, "app-uploads")
	if err := st.EnsureBucket(ctx, "tenant-a"); err == nil {
		t.Fatal("physical bucket missing must fail")
	}
	_ = d.EnsureBucket(ctx, "app-uploads")
	for _, b := range []string{"tenant-a", "tenant-b"} {
		if err := st.EnsureBucket(ctx, b); err != nil {
			t.Fatal(err)
		}
		if _, err := st.Put(ctx, b, "fotos/1.jpg", strings.NewReader(b), -1, PutOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := ReadAll(ctx, st, "tenant-b", "fotos/1.jpg", 100); string(got) != "tenant-b" {
		t.Fatalf("isolation: %q", got)
	}
	l, err := st.List(ctx, "tenant-a", "")
	if err != nil || len(l) != 1 || l[0].Key != "fotos/1.jpg" {
		t.Fatalf("list: %v %v", l, err)
	}
	if raw, _ := d.List(ctx, "app-uploads", ""); len(raw) != 2 || raw[0].Key != "tenant-a/fotos/1.jpg" {
		t.Fatalf("physical layout: %v", raw)
	}
	if u, _ := st.URL(ctx, "tenant-a", "fotos/1.jpg", time.Minute); !strings.Contains(u, "/app-uploads/tenant-a/fotos/1.jpg?") {
		t.Fatalf("url: %s", u)
	}
	for _, bad := range []string{"../tenant-b/fotos/1.jpg", ""} {
		if _, _, err := st.Get(ctx, "tenant-a", bad); err == nil {
			t.Errorf("key %q escaped its bucket", bad)
		}
	}
	if _, err := st.Put(ctx, "Tenant_A", "x", strings.NewReader("x"), 1, PutOptions{}); err == nil {
		t.Fatal("invalid logical bucket accepted")
	}
	if ok, _ := st.Exists(ctx, "tenant-a", "fotos/1.jpg"); !ok {
		t.Fatal("exists")
	}
	_ = st.Delete(ctx, "tenant-a", "fotos/1.jpg")
	if ok, _ := st.Exists(ctx, "tenant-a", "fotos/1.jpg"); ok {
		t.Fatal("not deleted")
	}
}
