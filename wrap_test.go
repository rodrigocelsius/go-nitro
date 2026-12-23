package nitro

import (
	"testing"

	"github.com/valyala/fasthttp"
)

func TestAsCtx_RoundTrip(t *testing.T) {
	app := New(Config{DisableDefaults: true, DisableRequestID: true, Security: SecurityConfig{DisableHeaders: true}})
	app.Get("/x", func(c *Ctx) error {
		return c.Write(200, []byte(`{"ok":true}`))
	})

	h := app.Handler()
	for _, path := range []string{"/x"} {
		fctx := &fasthttp.RequestCtx{}
		fctx.Request.SetRequestURI(path)
		fctx.Request.Header.SetMethod("GET")
		h(fctx)
		if fctx.Response.StatusCode() != 200 {
			t.Fatalf("%s status = %d", path, fctx.Response.StatusCode())
		}
	}
}
