package startgg

import (
	"context"
	"sort"
	"sync"
	"testing"
	"time"
)

type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*fakeTimer
}

type fakeTimer struct {
	at      time.Time
	f       func()
	stopped bool
}

func newFakeClock() *fakeClock { return &fakeClock{now: time.Unix(1_700_000_000, 0)} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) AfterFunc(d time.Duration, f func()) func() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &fakeTimer{at: c.now.Add(d), f: f}
	c.timers = append(c.timers, t)
	return func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		was := !t.stopped
		t.stopped = true
		return was
	}
}

// Advance moves time forward, firing due timers synchronously in order.
func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	target := c.now.Add(d)
	c.mu.Unlock()
	for {
		c.mu.Lock()
		sort.Slice(c.timers, func(i, j int) bool { return c.timers[i].at.Before(c.timers[j].at) })
		var due *fakeTimer
		for i, t := range c.timers {
			if !t.at.After(target) {
				due = t
				c.timers = append(c.timers[:i], c.timers[i+1:]...)
				break
			}
		}
		if due == nil {
			c.now = target
			c.mu.Unlock()
			return
		}
		if due.at.After(c.now) {
			c.now = due.at
		}
		c.mu.Unlock()
		if !due.stopped {
			due.f()
		}
	}
}

// waitAsync starts Wait in a goroutine and returns a channel receiving its result.
func waitAsync(l *Limiter, ctx context.Context, p Priority) <-chan error {
	ch := make(chan error, 1)
	ready := make(chan struct{})
	go func() {
		close(ready)
		ch <- l.Wait(ctx, p)
	}()
	<-ready
	return ch
}

// settle waits until the limiter has n queued waiters.
func settle(t *testing.T, l *Limiter, n int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, q := l.Stats(); q == n {
			return
		}
		time.Sleep(time.Millisecond)
	}
	_, q := l.Stats()
	t.Fatalf("expected %d queued, got %d", n, q)
}

func expectDone(t *testing.T, ch <-chan error, want bool) {
	t.Helper()
	select {
	case err := <-ch:
		if !want {
			t.Fatalf("expected waiting, got done (err=%v)", err)
		}
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
	case <-time.After(50 * time.Millisecond):
		if want {
			t.Fatal("expected done, still waiting")
		}
	}
}

func TestLimiterAllowsUpToLimitThenQueues(t *testing.T) {
	clk := newFakeClock()
	l := NewLimiter(3, time.Minute, clk)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if err := l.Wait(ctx, PriorityBackground); err != nil {
			t.Fatal(err)
		}
	}
	ch := waitAsync(l, ctx, PriorityBackground)
	settle(t, l, 1)
	expectDone(t, ch, false)

	clk.Advance(59 * time.Second)
	expectDone(t, ch, false)
	clk.Advance(time.Second)
	expectDone(t, ch, true)

	if used, q := l.Stats(); used != 1 || q != 0 {
		t.Fatalf("used=%d queued=%d, want 1,0", used, q)
	}
}

func TestLimiterSlidingWindow(t *testing.T) {
	clk := newFakeClock()
	l := NewLimiter(2, time.Minute, clk)
	ctx := context.Background()
	_ = l.Wait(ctx, PriorityBackground) // t=0
	clk.Advance(30 * time.Second)
	_ = l.Wait(ctx, PriorityBackground) // t=30
	ch := waitAsync(l, ctx, PriorityBackground)
	settle(t, l, 1)
	clk.Advance(30 * time.Second) // t=60: first grant expires
	expectDone(t, ch, true)

	ch2 := waitAsync(l, ctx, PriorityBackground)
	settle(t, l, 1)
	clk.Advance(29 * time.Second) // t=89: second still inside window
	expectDone(t, ch2, false)
	clk.Advance(time.Second) // t=90
	expectDone(t, ch2, true)
}

func TestLimiterPriorityOrder(t *testing.T) {
	clk := newFakeClock()
	l := NewLimiter(1, time.Minute, clk)
	ctx := context.Background()
	_ = l.Wait(ctx, PriorityBackground)

	bg := waitAsync(l, ctx, PriorityBackground)
	settle(t, l, 1)
	mut := waitAsync(l, ctx, PriorityMutation)
	settle(t, l, 2)

	clk.Advance(time.Minute)
	expectDone(t, mut, true)
	expectDone(t, bg, false)
	clk.Advance(time.Minute)
	expectDone(t, bg, true)
}

func TestLimiterCancel(t *testing.T) {
	clk := newFakeClock()
	l := NewLimiter(1, time.Minute, clk)
	_ = l.Wait(context.Background(), PriorityBackground)

	ctx, cancel := context.WithCancel(context.Background())
	ch := waitAsync(l, ctx, PriorityBackground)
	settle(t, l, 1)
	cancel()
	select {
	case err := <-ch:
		if err == nil {
			t.Fatal("expected ctx error")
		}
	case <-time.After(time.Second):
		t.Fatal("cancel did not unblock")
	}
	if _, q := l.Stats(); q != 0 {
		t.Fatalf("queued=%d after cancel", q)
	}
}

func TestLimiterPause(t *testing.T) {
	clk := newFakeClock()
	l := NewLimiter(10, time.Minute, clk)
	l.Pause(10 * time.Second)
	ch := waitAsync(l, context.Background(), PriorityMutation)
	settle(t, l, 1)
	clk.Advance(9 * time.Second)
	expectDone(t, ch, false)
	clk.Advance(time.Second)
	expectDone(t, ch, true)
}
