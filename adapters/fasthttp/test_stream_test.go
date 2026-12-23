package fasthttp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rodrigocelsius/go-nitro/core/v3/domain"
)

func TestAppTest_StreamedBody(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.txt")
	if err := os.WriteFile(p, []byte("conteudo"), 0o600); err != nil {
		t.Fatal(err)
	}
	app := New()
	app.Get("/f", func(c *domain.Ctx) error { return c.AdapterData.(*FastCtx).SendFile(p) })
	app.Get("/s", func(c *domain.Ctx) error {
		c.AdapterData.(*FastCtx).FasthttpCtx().SetBodyStream(strings.NewReader("fluxo"), -1)
		return nil
	})
	for path, want := range map[string]string{"/f": "conteudo", "/s": "fluxo"} {
		r, err := app.Test("GET", path, nil)
		if err != nil || string(r.Body()) != want {
			t.Fatalf("%s: %q %v", path, r.Body(), err)
		}
	}
}
