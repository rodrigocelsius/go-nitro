package nitro

import (
	"context"
	"crypto/subtle"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"
)

// Operations helpers for small deployments: a token-protected /metrics, a
// health probe built into the binary (distroless images have no curl for the
// Docker HEALTHCHECK) and the Prometheus text format for custom gauges.

// BearerTokenValid reports whether the Authorization header carries
// "Bearer <token>" (constant-time). An empty token never matches.
func BearerTokenValid(header, token string) bool {
	if token == "" {
		return false
	}
	got := strings.TrimSpace(strings.TrimPrefix(header, "Bearer "))
	return subtle.ConstantTimeCompare([]byte(got), []byte(token)) == 1
}

// PrometheusWithToken serves the metrics at path (default "/metrics") only to
// requests with "Authorization: Bearer <token>"; the rest get 404, so the
// route is not discoverable. An empty token registers nothing.
//
//	app.PrometheusWithToken(os.Getenv("METRICS_TOKEN"))
func (a *App) PrometheusWithToken(token string, path ...string) *App {
	if token == "" {
		return a
	}
	p := "/metrics"
	if len(path) > 0 && path[0] != "" {
		p = path[0]
	}
	h := a.MetricsHandler()
	a.Get(p, func(c *Ctx) error {
		if !BearerTokenValid(c.Header("Authorization"), token) {
			return Err(404, "NOT_FOUND", "Not found.")
		}
		return h(c)
	})
	return a
}

// RunHealthProbe makes the binary its own health check: called with the
// argument "health" (os.Args[1]) it GETs url and exits 0 on 200, 1 otherwise.
// Any other invocation returns immediately and the program starts normally.
// Call it first in main:
//
//	nitro.RunHealthProbe(fmt.Sprintf("http://127.0.0.1:%d/ready", port))
//	// Dockerfile: HEALTHCHECK CMD ["/server", "health"]
func RunHealthProbe(url string) {
	if len(os.Args) < 2 || os.Args[1] != "health" {
		return
	}
	os.Exit(probe(url))
}

func probe(url string) int {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		fmt.Fprintln(os.Stderr, "health:", err)
		return 1
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		fmt.Fprintln(os.Stderr, "health:", err)
		return 1
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintln(os.Stderr, "health: status", resp.StatusCode)
		return 1
	}
	return 0
}

// Metric is one sample in the Prometheus text format.
type Metric struct {
	Name  string
	Type  string // gauge or counter
	Help  string
	Value float64
}

// FormatMetrics writes metrics in the Prometheus text exposition format,
// sorted by name (serve it with Content-Type "text/plain; version=0.0.4").
func FormatMetrics(metrics []Metric) string {
	l := append([]Metric(nil), metrics...)
	sort.Slice(l, func(i, j int) bool { return l[i].Name < l[j].Name })
	var b strings.Builder
	for _, m := range l {
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s %s\n%s %g\n", m.Name, m.Help, m.Name, m.Type, m.Name, m.Value)
	}
	return b.String()
}
