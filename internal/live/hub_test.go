package live

import (
	"context"
	"testing"
	"time"
)

func TestWaitReturnsNewEvents(t *testing.T) {
	h := NewHub()
	h.Publish("a", 1)
	ev, latest, ok := h.Since(0)
	if !ok || latest != 1 || len(ev) != 1 || ev[0].Type != "a" {
		t.Fatalf("since 0: %+v %d %v", ev, latest, ok)
	}

	go func() {
		time.Sleep(20 * time.Millisecond)
		h.Publish("b", 2)
	}()
	start := time.Now()
	ev, latest, ok = h.Wait(context.Background(), 1, 5*time.Second)
	if !ok || latest != 2 || len(ev) != 1 || ev[0].Type != "b" || string(ev[0].Data) != "2" {
		t.Fatalf("wait: %+v %d %v", ev, latest, ok)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("wait did not wake up on publish")
	}

	// Nothing new: times out empty.
	ev, _, ok = h.Wait(context.Background(), 2, 30*time.Millisecond)
	if !ok || len(ev) != 0 {
		t.Fatalf("timeout: %+v %v", ev, ok)
	}
}

func TestSinceTooOldOrFromTheFuture(t *testing.T) {
	h := NewHub()
	for i := 0; i < historySize+10; i++ {
		h.Publish("x", i)
	}
	if _, _, ok := h.Since(3); ok {
		t.Fatal("events 4..10 are gone; must ask for a full reload")
	}
	if ev, _, ok := h.Since(h.Seq() - 2); !ok || len(ev) != 2 {
		t.Fatalf("recent: %d %v", len(ev), ok)
	}
	if _, _, ok := h.Since(h.Seq() + 5); ok {
		t.Fatal("seq from before a restart must ask for a full reload")
	}
}
