// Package live fans out server events to every connected device, via
// Server-Sent Events on the venue network and long-polling through the
// internet tunnel (Cloudflare quick tunnels do not pass SSE).
package live

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"
)

// historySize is how many recent events long-polling clients can catch up on.
const historySize = 512

// Event is one published event, numbered for long-polling.
type Event struct {
	Seq  uint64          `json:"seq"`
	Type string          `json:"type"`
	Data json.RawMessage `json:"data"`
}

// Hub broadcasts events to subscribers. Slow subscribers are disconnected
// (their browser reconnects and refetches) rather than blocking everyone.
type Hub struct {
	mu      sync.Mutex
	subs    map[chan []byte]struct{}
	seq     uint64
	history []Event       // ring of the last historySize events, oldest first
	changed chan struct{} // closed and replaced on every Publish
}

func NewHub() *Hub {
	return &Hub{subs: map[chan []byte]struct{}{}, changed: make(chan struct{})}
}

// Subscribe returns a channel of SSE-encoded messages. The channel is closed
// when cancel is called or the subscriber falls too far behind.
func (h *Hub) Subscribe() (msgs <-chan []byte, cancel func()) {
	ch := make(chan []byte, 64)
	h.mu.Lock()
	h.subs[ch] = struct{}{}
	h.mu.Unlock()
	return ch, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if _, ok := h.subs[ch]; ok {
			delete(h.subs, ch)
			close(ch)
		}
	}
}

// Publish sends an event of the given type with v as JSON data.
func (h *Hub) Publish(eventType string, v any) {
	data, err := json.Marshal(v)
	if err != nil {
		return
	}
	msg := []byte(fmt.Sprintf("event: %s\ndata: %s\n\n", eventType, data))
	h.mu.Lock()
	defer h.mu.Unlock()
	h.seq++
	if len(h.history) == historySize {
		h.history = append(h.history[:0], h.history[1:]...)
	}
	h.history = append(h.history, Event{Seq: h.seq, Type: eventType, Data: data})
	close(h.changed)
	h.changed = make(chan struct{})
	for ch := range h.subs {
		select {
		case ch <- msg:
		default:
			delete(h.subs, ch)
			close(ch)
		}
	}
}

// Seq returns the number of the latest event.
func (h *Hub) Seq() uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.seq
}

// Since returns the events after seq. complete is false when some of them
// are no longer kept (the caller must reload everything).
func (h *Hub) Since(seq uint64) (events []Event, latest uint64, complete bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.since(seq)
}

func (h *Hub) since(seq uint64) ([]Event, uint64, bool) {
	if seq > h.seq {
		return nil, h.seq, false // server restarted: numbering began again
	}
	if len(h.history) > 0 && seq+1 < h.history[0].Seq {
		return nil, h.seq, false
	}
	var out []Event
	for _, e := range h.history {
		if e.Seq > seq {
			out = append(out, e)
		}
	}
	return out, h.seq, true
}

// Wait is Since, but waits up to timeout for something new to happen.
func (h *Hub) Wait(ctx context.Context, seq uint64, timeout time.Duration) ([]Event, uint64, bool) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		h.mu.Lock()
		events, latest, complete := h.since(seq)
		changed := h.changed
		h.mu.Unlock()
		if len(events) > 0 || !complete {
			return events, latest, complete
		}
		select {
		case <-changed:
		case <-timer.C:
			return nil, latest, true
		case <-ctx.Done():
			return nil, latest, true
		}
	}
}

// Count returns the number of connected subscribers.
func (h *Hub) Count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subs)
}
