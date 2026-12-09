package notify

import (
	"context"
	"encoding/json"
	"sync"
	"time"
)

// streamEvent reaches a recipient's open streams: a new item, or (Item
// nil) a change of the unread count.
type streamEvent struct {
	TenantID    string    `json:"tenant_id"`
	RecipientID string    `json:"recipient_id"`
	Item        *FeedItem `json:"item,omitempty"`
}

// hub fans stream events out to the open streams of their recipient, in
// this process. Publishing never blocks: a slow stream drops events (the
// client catches up with the counter and the list).
type hub struct {
	mu    sync.Mutex
	subs  map[string]map[*subscription]struct{}
	relay Relay
	// origin tags relayed messages so a replica skips its own.
	origin string
	log    func(msg string, args ...any)
}

type subscription struct {
	ch chan streamEvent
}

func newHub() *hub { return &hub{subs: map[string]map[*subscription]struct{}{}} }

func streamKey(tenantID, recipientID string) string { return tenantID + "\x00" + recipientID }

// subscribe registers a stream; ok is false past max per recipient.
func (h *hub) subscribe(tenantID, recipientID string, max int) (*subscription, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	k := streamKey(tenantID, recipientID)
	if len(h.subs[k]) >= max {
		return nil, false
	}
	s := &subscription{ch: make(chan streamEvent, 16)}
	if h.subs[k] == nil {
		h.subs[k] = map[*subscription]struct{}{}
	}
	h.subs[k][s] = struct{}{}
	return s, true
}

func (h *hub) unsubscribe(tenantID, recipientID string, s *subscription) {
	h.mu.Lock()
	defer h.mu.Unlock()
	k := streamKey(tenantID, recipientID)
	delete(h.subs[k], s)
	if len(h.subs[k]) == 0 {
		delete(h.subs, k)
	}
}

// open counts a recipient's open streams.
func (h *hub) open(tenantID, recipientID string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subs[streamKey(tenantID, recipientID)])
}

// streams counts open streams (tests, gauges).
func (h *hub) streams() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, m := range h.subs {
		n += len(m)
	}
	return n
}

// deliver hands e to this process's streams.
func (h *hub) deliver(e streamEvent) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for s := range h.subs[streamKey(e.TenantID, e.RecipientID)] {
		select {
		case s.ch <- e:
		default:
		}
	}
}

type relayEnvelope struct {
	Origin string      `json:"o"`
	Event  streamEvent `json:"e"`
	// Item fields hidden from the API (json:"-") travel here.
	TenantID    string `json:"t"`
	RecipientID string `json:"r"`
}

// publish delivers locally and relays to other replicas.
func (h *hub) publish(e streamEvent) {
	h.deliver(e)
	if h.relay == nil {
		return
	}
	raw, err := json.Marshal(relayEnvelope{Origin: h.origin, Event: e, TenantID: e.TenantID, RecipientID: e.RecipientID})
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := h.relay.Publish(ctx, raw); err != nil && h.log != nil {
		h.log("notify: relay publish", "err", err)
	}
}

// receive handles a relayed message from another replica.
func (h *hub) receive(raw []byte) {
	var env relayEnvelope
	if json.Unmarshal(raw, &env) != nil || env.Origin == h.origin || env.TenantID != env.Event.TenantID {
		return
	}
	if it := env.Event.Item; it != nil {
		it.TenantID, it.RecipientID = env.TenantID, env.RecipientID
	}
	h.deliver(env.Event)
}

func (h *hub) item(it *FeedItem) {
	h.publish(streamEvent{TenantID: it.TenantID, RecipientID: it.RecipientID, Item: it})
}

func (h *hub) count(tenantID, recipientID string) {
	h.publish(streamEvent{TenantID: tenantID, RecipientID: recipientID})
}

// Relay carries feed events between replicas (Redis pub/sub:
// notify/redisrelay). Without one, a stream sees only what its own replica
// delivered; clients catch up on the next counter poll.
type Relay interface {
	Publish(ctx context.Context, msg []byte) error
	// Subscribe calls handle for every message until ctx is done.
	Subscribe(ctx context.Context, handle func(msg []byte)) error
}

// WithRelay shares feed events across replicas.
func WithRelay(r Relay) Option { return func(n *Notify) { n.relay = r } }
