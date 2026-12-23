//go:build integration

package s3_test

import (
	"context"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/modules/storage/s3/v3"
	"github.com/rodrigocelsius/go-nitro/modules/storage/v3"
)

// NITRO_S3_ENDPOINT=127.0.0.1:9000 NITRO_S3_ACCESS_KEY=… NITRO_S3_SECRET_KEY=… go test -tags integration
func TestS3Store(t *testing.T) {
	ep := os.Getenv("NITRO_S3_ENDPOINT")
	if ep == "" {
		t.Skip("set NITRO_S3_ENDPOINT")
	}
	ctx := context.Background()
	st, err := s3.New(s3.Config{Endpoint: ep, AccessKey: os.Getenv("NITRO_S3_ACCESS_KEY"), SecretKey: os.Getenv("NITRO_S3_SECRET_KEY")})
	if err != nil {
		t.Fatal(err)
	}
	b := "nitro-storage-test"
	if err := st.EnsureBucket(ctx, b); err != nil {
		t.Fatal(err)
	}
	if err := st.EnsureBucket(ctx, b); err != nil {
		t.Fatal("EnsureBucket twice:", err)
	}
	if _, err := st.Put(ctx, b, "a/x.txt", strings.NewReader("ola"), 3, storage.PutOptions{ContentType: "text/plain"}); err != nil {
		t.Fatal(err)
	}
	got, err := storage.ReadAll(ctx, st, b, "a/x.txt", 10)
	if err != nil || string(got) != "ola" {
		t.Fatalf("%q %v", got, err)
	}
	if _, _, err := st.Get(ctx, b, "nada"); err != storage.ErrNotFound {
		t.Fatalf("missing: %v", err)
	}
	l, err := st.List(ctx, b, "a/")
	if err != nil || len(l) != 1 || l[0].Size != 3 {
		t.Fatalf("list: %v %v", l, err)
	}
	u, err := st.URL(ctx, b, "a/x.txt", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || string(body) != "ola" {
		t.Fatalf("presigned: %d %q", resp.StatusCode, body)
	}
	// Presigned against another host name of the same service (the public address).
	pub, err := s3.New(s3.Config{Endpoint: ep, PublicEndpoint: strings.Replace(ep, "127.0.0.1", "localhost", 1),
		AccessKey: os.Getenv("NITRO_S3_ACCESS_KEY"), SecretKey: os.Getenv("NITRO_S3_SECRET_KEY")})
	if err != nil {
		t.Fatal(err)
	}
	u, err = pub.URL(ctx, b, "a/x.txt", time.Minute)
	if err != nil || !strings.HasPrefix(u, "http://localhost") {
		t.Fatalf("public url: %s %v", u, err)
	}
	if resp, err := http.Get(u); err != nil || resp.StatusCode != 200 {
		t.Fatalf("public presigned: %v %v", err, resp)
	} else {
		resp.Body.Close()
	}
	if err := st.Delete(ctx, b, "a/x.txt"); err != nil {
		t.Fatal(err)
	}
	if err := st.Delete(ctx, b, "a/x.txt"); err != nil {
		t.Fatal("delete twice:", err)
	}
	if ok, _ := st.Exists(ctx, b, "a/x.txt"); ok {
		t.Fatal("not deleted")
	}
}
