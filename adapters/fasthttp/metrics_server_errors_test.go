package fasthttp

import (
	"strings"
	"testing"
	"time"

	"github.com/rodrigocelsius/go-nitro/core/v3/domain"
	"github.com/valyala/fasthttp"
)

func TestMetrics_ServerErrorsCountOnly5xx(t *testing.T) {
	mc := NewMetricsCollector()
	for _, code := range []int{200, 404, 422, 429, 500, 503} {
		mc.RecordRequest(code, time.Millisecond)
	}
	if s := mc.GetRequestStats(); s.ErrorCount != 5 || s.ServerErrors != 2 {
		t.Fatalf("errors=%d server=%d", s.ErrorCount, s.ServerErrors)
	}
	fctx := &fasthttp.RequestCtx{}
	c := &domain.Ctx{AdapterData: &FastCtx{fasthttpReq: fctx}}
	_ = PrometheusHandler(mc)(c)
	if !strings.Contains(string(fctx.Response.Body()), "nitro_requests_server_errors 2\n") {
		t.Fatalf("%s", fctx.Response.Body())
	}
}
