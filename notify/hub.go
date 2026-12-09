package notify

import "sync"

// hub fans feed items out to the open streams of their recipient, in this
// process. Publishing never blocks: a slow stream drops items (the client
// catches up with the counter and the list).
type hub struct {
	mu   sync.Mutex
	subs map[string]map[*subscription]struct{}
	// relay, when set, also sends items to other replicas (Redis pub/sub).
	relay func(item *FeedItem)
}

type subscription struct {
	ch chan *FeedItem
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
	s := &subscription{ch: make(chan *FeedItem, 16)}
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

// deliver hands item to this process's streams.
func (h *hub) deliver(item *FeedItem) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for s := range h.subs[streamKey(item.TenantID, item.RecipientID)] {
		select {
		case s.ch <- item:
		default:
		}
	}
}

// publish delivers locally and relays to other replicas.
func (h *hub) publish(item *FeedItem) {
	h.deliver(item)
	if h.relay != nil {
		h.relay(item)
	}
}
