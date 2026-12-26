package webhooks

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rodrigocelsius/go-nitro/core/v3/domain"
	"github.com/rodrigocelsius/go-nitro/modules/webhooks/v3/safehttp"
	"github.com/rodrigocelsius/go-nitro/modules/webhooks/v3/signature"
)

// ErrRunning is returned by Start when this Webhooks is already dispatching.
var ErrRunning = errors.New("webhooks: dispatcher already running")

// Start runs Config.Workers delivery workers and the maintenance loop until
// ctx is done, then waits for attempts in flight (bounded by
// Config.Timeout). Run it on every replica: deliveries are leased, so each
// attempt happens once.
func (w *Webhooks) Start(ctx context.Context) error {
	w.runMu.Lock()
	if w.running {
		w.runMu.Unlock()
		return ErrRunning
	}
	w.running = true
	w.runMu.Unlock()
	defer func() {
		w.runMu.Lock()
		w.running = false
		w.runMu.Unlock()
	}()
	var wg sync.WaitGroup
	for range w.cfg.Workers {
		wg.Go(func() { w.worker(ctx) })
	}
	wg.Go(func() { w.maintain(ctx) })
	wg.Wait()
	return nil
}

func (w *Webhooks) worker(ctx context.Context) {
	for ctx.Err() == nil {
		n, err := w.deliverNext(ctx)
		if err != nil {
			w.log.Error("webhooks: dispatcher", "err", err)
		}
		if n > 0 {
			continue
		}
		t := time.NewTimer(w.cfg.PollInterval)
		select {
		case <-ctx.Done():
		case <-w.wake:
		case <-t.C:
		}
		t.Stop()
	}
}

// Flush delivers every delivery due now, one at a time, and returns how many
// attempts it made: for tests, or to run delivery from a cron job instead
// of Start.
func (w *Webhooks) Flush(ctx context.Context) (int, error) {
	total := 0
	for {
		n, err := w.deliverNext(ctx)
		total += n
		if err != nil || n == 0 {
			return total, err
		}
	}
}

// deliverNext leases one due delivery and processes it.
func (w *Webhooks) deliverNext(ctx context.Context) (int, error) {
	now := w.now().UTC()
	ds, err := w.store.ClaimDeliveries(ctx, w.owner, now, now.Add(w.cfg.Lease), 1)
	if err != nil || len(ds) == 0 {
		return 0, err
	}
	for _, d := range ds {
		w.process(context.WithoutCancel(ctx), d)
	}
	return len(ds), nil
}

// outcome of one HTTP call.
type outcome struct {
	status     int
	latency    time.Duration
	response   string
	err        error
	retryAfter time.Duration
}

func (w *Webhooks) process(ctx context.Context, d *Delivery) {
	now := w.now().UTC()
	ctx, sp := domain.DefaultTracer().Start(ctx, "webhooks.attempt")
	defer sp.End()
	sp.SetAttribute("webhooks.delivery_id", d.ID)
	sp.SetAttribute("webhooks.endpoint_id", d.EndpointID)
	sp.SetAttribute("webhooks.message_id", d.MessageID)
	sp.SetAttribute("webhooks.tenant_id", d.TenantID)
	meter := domain.DefaultMeter()
	meter.Histogram("webhooks.queue.delay_ms").Record(float64(now.Sub(d.NextAt).Milliseconds()))
	result := func(r string) {
		sp.SetAttribute("webhooks.result", r)
		meter.Counter("webhooks.attempts").Add(1, "result", r)
	}
	finish := func(f Finish) {
		if err := w.store.FinishDelivery(ctx, d.ID, w.owner, f); err != nil {
			if errors.Is(err, ErrLeaseLost) {
				w.log.Warn("webhooks: delivery lease lost (attempt took longer than Lease)", "delivery", d.ID)
				return
			}
			w.log.Error("webhooks: finish delivery", "delivery", d.ID, "err", err)
		}
	}
	m, err := w.store.MessageByID(ctx, d.MessageID)
	if err != nil {
		result("skipped")
		finish(Finish{Status: DeliveryFailed, Attempts: d.Attempts, LastStatus: d.LastStatus})
		return
	}
	sp.SetAttribute("webhooks.event_type", m.EventType)
	e, err := w.store.EndpointByID(ctx, d.EndpointID)
	if err != nil || e.Status != EndpointActive {
		// Deleted or disabled meanwhile: Recover sends it once re-enabled.
		result("skipped")
		finish(Finish{Status: DeliveryFailed, Attempts: d.Attempts, LastStatus: d.LastStatus})
		return
	}
	if until, open := w.breaker.allow(e.ID, now); !open {
		result("postponed")
		finish(Finish{Status: DeliveryPending, Attempts: d.Attempts, LastStatus: d.LastStatus, NextAt: until})
		return
	}
	keys, err := w.signingKeys(e, now)
	if err != nil {
		w.log.Error("webhooks: endpoint secret", "endpoint", e.ID, "err", err)
		finish(Finish{Status: DeliveryPending, Attempts: d.Attempts, LastStatus: d.LastStatus, NextAt: now.Add(w.cfg.maxStep())})
		return
	}
	out := w.send(ctx, e, m, keys, now)
	sp.SetAttribute("http.response.status_code", out.status)
	meter.Histogram("webhooks.attempt.latency_ms").Record(float64(out.latency.Milliseconds()))
	a := &Attempt{ID: newID(), DeliveryID: d.ID, MessageID: m.ID, EndpointID: e.ID, At: now,
		StatusCode: out.status, LatencyMS: out.latency.Milliseconds(), Response: out.response}
	if out.err != nil {
		a.Error = errorText(out.err)
	}
	f := Finish{Attempts: d.Attempts + 1, LastStatus: out.status, Attempt: a}
	switch {
	case out.err == nil && out.status >= 200 && out.status < 300:
		f.Status = DeliverySucceeded
		result("succeeded")
		w.breaker.success(e.ID)
		if e.FailingSince != nil {
			if err := w.store.SetEndpointFailing(ctx, e.ID, nil); err != nil {
				w.log.Error("webhooks: endpoint health", "endpoint", e.ID, "err", err)
			}
		}
		finish(f)
		return
	case out.status == http.StatusGone:
		f.Status = DeliveryFailed
		result("gone")
		finish(f)
		w.disable(ctx, e, "gone", now)
		return
	}
	w.breaker.failure(e.ID, now, w.cfg.BreakerThreshold, w.cfg.BreakerCooldown)
	if f.Attempts > len(w.cfg.schedule) {
		f.Status = DeliveryFailed
		result("failed")
		finish(f)
		w.emit(ctx, Notice{Kind: EventMessageFailed, TenantID: e.TenantID, EndpointID: e.ID, MessageID: m.ID})
	} else {
		f.Status = DeliveryPending
		result("retry")
		f.NextAt = now.Add(w.wait(f.Attempts, out.retryAfter))
		finish(f)
	}
	w.unhealthy(ctx, e, now)
}

// wait before attempt n+1 (n attempts made): the schedule step with jitter,
// or the receiver's Retry-After when longer, capped at the longest step.
func (w *Webhooks) wait(n int, retryAfter time.Duration) time.Duration {
	step := w.cfg.schedule[n-1]
	d := step + time.Duration(float64(step)*w.cfg.Jitter*w.jitter())
	if retryAfter > d {
		d = retryAfter
	}
	return min(d, w.cfg.maxStep())
}

// unhealthy records a failure on the endpoint and disables it after
// Config.DisableAfter without a success.
func (w *Webhooks) unhealthy(ctx context.Context, e *Endpoint, now time.Time) {
	if e.FailingSince == nil {
		if err := w.store.SetEndpointFailing(ctx, e.ID, &now); err != nil {
			w.log.Error("webhooks: endpoint health", "endpoint", e.ID, "err", err)
		}
		return
	}
	if now.Sub(*e.FailingSince) >= w.cfg.DisableAfter {
		w.disable(ctx, e, "failing", now)
	}
}

func (w *Webhooks) disable(ctx context.Context, e *Endpoint, reason string, now time.Time) {
	ok, err := w.store.DisableEndpoint(ctx, e.ID, reason, now)
	if err != nil {
		w.log.Error("webhooks: disable endpoint", "endpoint", e.ID, "err", err)
		return
	}
	if ok {
		w.log.Warn("webhooks: endpoint disabled", "endpoint", e.ID, "tenant", e.TenantID, "reason", reason)
		w.emit(ctx, Notice{Kind: EventEndpointDisabled, TenantID: e.TenantID, EndpointID: e.ID, Reason: reason})
	}
}

// send makes one signed POST.
func (w *Webhooks) send(ctx context.Context, e *Endpoint, m *Message, keys [][]byte, now time.Time) outcome {
	body, prefix, err := w.render(ctx, e, m)
	if err != nil {
		return outcome{err: err}
	}
	ctx, cancel := context.WithTimeout(ctx, w.cfg.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.URL, bytes.NewReader(body))
	if err != nil {
		return outcome{err: err}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", w.cfg.UserAgent)
	sigs := signature.SignatureHeader(keys, m.ID, now, body)
	if w.edKey != nil {
		sigs += " " + signature.SignEd25519(w.edKey, m.ID, now, body)
	}
	for name, v := range map[string]string{signature.HeaderID: m.ID,
		signature.HeaderTimestamp: strconv.FormatInt(now.Unix(), 10), signature.HeaderSignature: sigs} {
		req.Header.Set(name, v)
		if prefix != "" {
			req.Header.Set(prefix+strings.TrimPrefix(name, "webhook"), v)
		}
	}
	start := time.Now()
	resp, err := w.client.Do(req)
	if err != nil {
		return outcome{latency: time.Since(start), err: err}
	}
	defer resp.Body.Close()
	head, _ := io.ReadAll(io.LimitReader(resp.Body, int64(w.cfg.MaxResponse)))
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	o := outcome{status: resp.StatusCode, latency: time.Since(start), response: strings.ToValidUTF8(string(head), "�")}
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable {
		o.retryAfter = parseRetryAfter(resp.Header.Get("Retry-After"), now)
	}
	return o
}

func parseRetryAfter(v string, now time.Time) time.Duration {
	if v == "" {
		return 0
	}
	if s, err := strconv.Atoi(v); err == nil && s > 0 {
		return time.Duration(min(s, 7*24*3600)) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil && t.After(now) {
		return t.Sub(now)
	}
	return 0
}

// errorText keeps an attempt's error short and free of the request URL's
// query (which may carry tokens).
func errorText(err error) string {
	// The receiver's resolved address stays private: naming it would turn
	// the attempt log into an oracle for internal DNS names.
	if errors.Is(err, safehttp.ErrBlockedAddress) {
		return safehttp.ErrBlockedAddress.Error()
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		if ue.Timeout() {
			return "timeout"
		}
		err = ue.Err
	}
	s := err.Error()
	switch {
	case errors.Is(err, context.DeadlineExceeded) || strings.Contains(s, "Client.Timeout"):
		s = "timeout"
	case len(s) > 300:
		s = s[:300]
	}
	return s
}

// breakers is the per-endpoint circuit breaker of this process.
type breakers struct {
	mu sync.Mutex
	m  map[string]*breaker
}

type breaker struct {
	fails     int
	openUntil time.Time
	cooldown  time.Duration
}

func newBreakers() *breakers { return &breakers{m: map[string]*breaker{}} }

// allow reports whether an attempt may go now; when not, until is when the
// circuit lets the next one through.
func (b *breakers) allow(id string, now time.Time) (until time.Time, ok bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.m[id]
	if s == nil || s.openUntil.IsZero() {
		return time.Time{}, true
	}
	if now.Before(s.openUntil) {
		return s.openUntil, false
	}
	// Half open: this attempt probes; the others wait for its outcome.
	s.openUntil = now.Add(s.cooldown)
	return time.Time{}, true
}

func (b *breakers) failure(id string, now time.Time, threshold int, cooldown time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.m[id]
	if s == nil {
		s = &breaker{}
		b.m[id] = s
	}
	s.fails++
	s.cooldown = cooldown
	if s.fails >= threshold {
		s.openUntil = now.Add(cooldown)
	}
	if len(b.m) > 100_000 {
		clear(b.m)
	}
}

func (b *breakers) success(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.m, id)
}
