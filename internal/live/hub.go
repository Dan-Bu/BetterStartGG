// Package live fans out server events to every connected device via
// Server-Sent Events.
package live

import (
	"encoding/json"
	"fmt"
	"sync"
)

// Hub broadcasts events to subscribers. Slow subscribers are disconnected
// (their browser reconnects and refetches) rather than blocking everyone.
type Hub struct {
	mu   sync.Mutex
	subs map[chan []byte]struct{}
}

func NewHub() *Hub { return &Hub{subs: map[chan []byte]struct{}{}} }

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
	for ch := range h.subs {
		select {
		case ch <- msg:
		default:
			delete(h.subs, ch)
			close(ch)
		}
	}
}

// Count returns the number of connected subscribers.
func (h *Hub) Count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subs)
}
