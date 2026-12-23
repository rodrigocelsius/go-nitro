package sqladapter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sync"
	"time"

	"github.com/rodrigocelsius/go-nitro/core/v3/queue"
)

// QueueSchemaSQL creates the table of the Postgres queue. Put it in a migration
// (the application role then needs no DDL), or call Queue.EnsureSchema.
const QueueSchemaSQL = `CREATE TABLE IF NOT EXISTS nitro_queue (
    id           text PRIMARY KEY,
    queue        text NOT NULL,
    payload      jsonb NOT NULL,
    metadata     jsonb,
    attempts     integer NOT NULL DEFAULT 0,
    max_retry    integer NOT NULL,
    available_at timestamptz NOT NULL DEFAULT now(),
    last_error   text,
    created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS nitro_queue_ready ON nitro_queue (queue, available_at) WHERE attempts < max_retry;`

// QueueConfig tunes the Postgres queue.
type QueueConfig struct {
	// Poll is how often idle workers look for messages (default 1s).
	Poll time.Duration
	// Batch is how many messages one poll claims (default 10).
	Batch int
	// Workers is how many handlers run at once in this process (default 2).
	Workers int
	// MaxRetry is the default attempts before a message is dead (default 8).
	MaxRetry int
	// Lease is how long a claimed message stays reserved; if the process dies,
	// another replica takes it after this (default 5m). Handlers must finish sooner.
	Lease time.Duration
	// Context, when set, prepares the handler ctx from the message (e.g. put
	// metadata["tenant_id"] on it so RLS applies).
	Context func(ctx context.Context, msg *queue.Message) context.Context
}

// Queue is a durable queue.Queue on Postgres: no broker to run. Messages live
// in the nitro_queue table, workers claim them with FOR UPDATE SKIP LOCKED (any
// number of replicas, each message once), failures retry with exponential
// backoff and, after MaxRetry attempts, stay in the table as dead letters
// (Stats.Failed, last_error) for inspection. A message that succeeds is deleted.
//
// Publish joins the transaction of ctx: publish inside db.InTx and the message
// exists only if the business write commits (transactional outbox).
//
//	q := sqladapter.NewQueue(db, sqladapter.QueueConfig{})
//	_ = q.Subscribe("emails", sendEmail)
//	_ = q.Start(ctx)
//	err := db.InTx(ctx, func(ctx context.Context) error {
//	    if _, err := orders.Insert(ctx, &o); err != nil {
//	        return err
//	    }
//	    return q.Publish(ctx, "emails", Email{To: o.Email})
//	})
//
// Delivery is at least once (a handler that runs past Lease, or a crash after
// the handler but before the delete, runs it again): make handlers idempotent.
// Latency is up to Poll. Postgres only.
type Queue struct {
	db  *DB
	cfg QueueConfig

	mu       sync.Mutex
	handlers map[string]queue.Handler
	cancel   context.CancelFunc
	wg       sync.WaitGroup
}

var _ queue.Queue = (*Queue)(nil)
var _ queue.MetaPublisher = (*Queue)(nil)

// NewQueue returns the queue (nothing runs until Start).
func NewQueue(db *DB, cfg QueueConfig) *Queue {
	if cfg.Poll <= 0 {
		cfg.Poll = time.Second
	}
	if cfg.Batch <= 0 {
		cfg.Batch = 10
	}
	if cfg.Workers <= 0 {
		cfg.Workers = 2
	}
	if cfg.MaxRetry <= 0 {
		cfg.MaxRetry = 8
	}
	if cfg.Lease <= 0 {
		cfg.Lease = 5 * time.Minute
	}
	return &Queue{db: db, cfg: cfg, handlers: map[string]queue.Handler{}}
}

// EnsureSchema runs QueueSchemaSQL (needs CREATE privilege).
func (q *Queue) EnsureSchema(ctx context.Context) error {
	if err := q.db.postgresOnly("Queue"); err != nil {
		return err
	}
	_, err := q.db.Gateway().Exec(ctx, "ddl", QueueSchemaSQL, nil)
	return err
}

// Publish enqueues payload (JSON-encoded) on name.
func (q *Queue) Publish(ctx context.Context, name string, payload interface{}) error {
	return q.PublishWithOptions(ctx, name, payload)
}

// PublishWithOptions enqueues with metadata and a per-message MaxRetry.
func (q *Queue) PublishWithOptions(ctx context.Context, name string, payload interface{}, opts ...queue.PublishOption) error {
	if err := q.db.postgresOnly("Queue"); err != nil {
		return err
	}
	if name == "" {
		return errors.New("sqladapter: Queue.Publish needs a queue name")
	}
	o := queue.ApplyPublishOptions(opts...)
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("sqladapter: Queue.Publish: %w", err)
	}
	var meta any
	if len(o.Metadata) > 0 {
		b, _ := json.Marshal(o.Metadata)
		meta = string(b)
	}
	retry := q.cfg.MaxRetry
	if o.MaxRetry > 0 {
		retry = o.MaxRetry
	}
	_, err = q.db.Gateway().Exec(ctx, "insert",
		`INSERT INTO nitro_queue (id, queue, payload, metadata, max_retry) VALUES ($1, $2, $3::jsonb, $4::jsonb, $5)`,
		[]any{queue.NewMessageID(), name, string(body), meta, retry})
	return err
}

// Subscribe registers the handler of name (one per queue name).
func (q *Queue) Subscribe(name string, h queue.Handler) error {
	if name == "" || h == nil {
		return errors.New("sqladapter: Queue.Subscribe needs a name and a handler")
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	q.handlers[name] = h
	return nil
}

// Start runs the workers until ctx ends or Stop.
func (q *Queue) Start(ctx context.Context) error {
	if err := q.db.postgresOnly("Queue"); err != nil {
		return err
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.cancel != nil {
		return errors.New("sqladapter: Queue already started")
	}
	ctx, q.cancel = context.WithCancel(ctx)
	jobs := make(chan *queue.Message)
	for i := 0; i < q.cfg.Workers; i++ {
		q.wg.Add(1)
		go func() {
			defer q.wg.Done()
			for m := range jobs {
				q.run(ctx, m)
			}
		}()
	}
	q.wg.Add(1)
	go func() {
		defer q.wg.Done()
		defer close(jobs)
		t := time.NewTicker(q.cfg.Poll)
		defer t.Stop()
		for {
			n, err := q.poll(ctx, jobs)
			if err != nil && ctx.Err() == nil {
				slog.Warn("nitro queue: poll failed", "error", err)
			}
			if n == q.cfg.Batch {
				continue // more may be waiting
			}
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
	return nil
}

// Stop stops polling and waits for running handlers.
func (q *Queue) Stop() error {
	q.mu.Lock()
	c := q.cancel
	q.cancel = nil
	q.mu.Unlock()
	if c != nil {
		c()
	}
	q.wg.Wait()
	return nil
}

func (q *Queue) names() []string {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := make([]string, 0, len(q.handlers))
	for n := range q.handlers {
		out = append(out, n)
	}
	return out
}

// poll claims up to Batch ready messages (bumping available_at by Lease as the
// reservation) and hands them to the workers.
func (q *Queue) poll(ctx context.Context, jobs chan<- *queue.Message) (int, error) {
	names := q.names()
	if len(names) == 0 {
		return 0, nil
	}
	rows, err := q.db.Gateway().Query(ctx, `UPDATE nitro_queue SET attempts = attempts + 1,
		available_at = now() + make_interval(secs => $3)
		WHERE id IN (SELECT id FROM nitro_queue WHERE queue = ANY($1) AND attempts < max_retry AND available_at <= now()
		  ORDER BY available_at LIMIT $2 FOR UPDATE SKIP LOCKED)
		RETURNING id, queue, payload::text AS payload, metadata::text AS metadata, attempts, max_retry, created_at`,
		[]any{names, q.cfg.Batch, q.cfg.Lease.Seconds()})
	if err != nil {
		return 0, err
	}
	for _, r := range rows {
		m := &queue.Message{ID: asText(r["id"]), Queue: asText(r["queue"]), Payload: json.RawMessage(asText(r["payload"])),
			State: queue.StateProcessing, Attempts: asInt(r["attempts"]), MaxRetry: asInt(r["max_retry"])}
		if t, ok := r["created_at"].(time.Time); ok {
			m.CreatedAt = t
		}
		if md := asText(r["metadata"]); md != "" {
			_ = json.Unmarshal([]byte(md), &m.Metadata)
		}
		select {
		case jobs <- m:
		case <-ctx.Done():
			return len(rows), nil // reserved rows come back after Lease
		}
	}
	return len(rows), nil
}

func asInt(v any) int {
	switch x := v.(type) {
	case int64:
		return int(x)
	case int32:
		return int(x)
	case int:
		return x
	}
	return 0
}

// Backoff is the wait before attempt n+1 (10s, 20s, 40s… up to 1h).
func Backoff(attempt int) time.Duration {
	d := 10 * time.Second * time.Duration(math.Pow(2, float64(max(attempt-1, 0))))
	return min(d, time.Hour)
}

func (q *Queue) run(ctx context.Context, m *queue.Message) {
	q.mu.Lock()
	h := q.handlers[m.Queue]
	q.mu.Unlock()
	hctx := ctx
	if q.cfg.Context != nil {
		hctx = q.cfg.Context(ctx, m)
	}
	err := safeHandle(hctx, h, m)
	// The bookkeeping must happen even if ctx was cancelled mid-handler.
	bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err == nil {
		if _, derr := q.db.Gateway().Exec(bg, "delete", `DELETE FROM nitro_queue WHERE id = $1`, []any{m.ID}); derr != nil {
			slog.Warn("nitro queue: delete after success failed (will run again)", "id", m.ID, "error", derr)
		}
		return
	}
	msg := err.Error()
	if len(msg) > 2000 {
		msg = msg[:2000]
	}
	if _, uerr := q.db.Gateway().Exec(bg, "update",
		`UPDATE nitro_queue SET last_error = $2, available_at = now() + make_interval(secs => $3) WHERE id = $1`,
		[]any{m.ID, msg, Backoff(m.Attempts).Seconds()}); uerr != nil {
		slog.Warn("nitro queue: failure not recorded", "id", m.ID, "error", uerr)
	}
	if m.Attempts >= m.MaxRetry {
		slog.Error("nitro queue: message is dead (no more retries)", "queue", m.Queue, "id", m.ID, "error", msg)
	}
}

func safeHandle(ctx context.Context, h queue.Handler, m *queue.Message) (err error) {
	if h == nil {
		return fmt.Errorf("no handler for queue %q", m.Queue)
	}
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("handler panic: %v", r)
		}
	}()
	return h(ctx, m)
}

// Stats counts the messages of name: Pending (waiting or retrying), Failed
// (dead: out of retries) and Total. Processing and Completed are not tracked
// (succeeded messages are deleted).
func (q *Queue) Stats(ctx context.Context, name string) (*queue.Stats, error) {
	if err := q.db.postgresOnly("Queue"); err != nil {
		return nil, err
	}
	rows, err := q.db.Gateway().Query(ctx, `SELECT count(*) FILTER (WHERE attempts < max_retry) AS pending,
		count(*) FILTER (WHERE attempts >= max_retry) AS failed, count(*) AS total FROM nitro_queue WHERE queue = $1`,
		[]any{name})
	if err != nil {
		return nil, err
	}
	s := &queue.Stats{}
	if len(rows) == 1 {
		s.Pending, s.Failed, s.Total = int64(asInt(rows[0]["pending"])), int64(asInt(rows[0]["failed"])), int64(asInt(rows[0]["total"]))
	}
	return s, nil
}
