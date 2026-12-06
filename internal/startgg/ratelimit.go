package startgg

import (
	"context"
	"sync"
	"time"
)

// Priority orders requests waiting for rate-limit capacity. Higher runs first.
type Priority int

const (
	PriorityBackground  Priority = iota // poller refreshes
	PriorityInteractive                 // a person is waiting for this read
	PriorityMutation                    // writes (reports, calls, resets)
	numPriorities
)

// Clock abstracts time for tests.
type Clock interface {
	Now() time.Time
	// AfterFunc calls f in its own goroutine after d. The returned func stops the timer.
	AfterFunc(d time.Duration, f func()) (stop func() bool)
}

type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }
func (realClock) AfterFunc(d time.Duration, f func()) func() bool {
	return time.AfterFunc(d, f).Stop
}

// Limiter enforces start.gg's "at most N requests per sliding window" rule
// (80 per 60s) per token. Instead of failing, callers queue; when capacity
// frees up it goes to the highest priority, oldest waiter first.
type Limiter struct {
	limit  int
	window time.Duration
	clock  Clock

	mu          sync.Mutex
	history     []time.Time // grant times inside the window, ascending
	queues      [numPriorities][]*waiter
	pausedUntil time.Time
	timerArmed  bool
}

type waiter struct {
	ch      chan struct{}
	granted bool
}

// NewLimiter returns a limiter allowing limit requests per window.
// clock may be nil to use real time.
func NewLimiter(limit int, window time.Duration, clock Clock) *Limiter {
	if clock == nil {
		clock = realClock{}
	}
	return &Limiter{limit: limit, window: window, clock: clock}
}

// DefaultLimiter matches start.gg's documented limit with a small safety margin.
func DefaultLimiter() *Limiter { return NewLimiter(75, 60*time.Second, nil) }

// Wait blocks until the request may be sent or ctx is done.
func (l *Limiter) Wait(ctx context.Context, p Priority) error {
	if p < 0 || p >= numPriorities {
		p = PriorityBackground
	}
	l.mu.Lock()
	now := l.clock.Now()
	l.prune(now)
	if l.queued() == 0 && l.hasCapacity(now) {
		l.history = append(l.history, now)
		l.mu.Unlock()
		return nil
	}
	w := &waiter{ch: make(chan struct{})}
	l.queues[p] = append(l.queues[p], w)
	l.arm(now)
	l.mu.Unlock()

	select {
	case <-w.ch:
		return nil
	case <-ctx.Done():
		l.mu.Lock()
		defer l.mu.Unlock()
		if w.granted {
			// Capacity was handed over just as ctx ended; the slot is spent anyway.
			return nil
		}
		l.remove(p, w)
		return ctx.Err()
	}
}

// Pause stops all grants for d, e.g. after start.gg reported a rate limit
// that our own accounting missed (another app sharing the token).
func (l *Limiter) Pause(d time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	until := l.clock.Now().Add(d)
	if until.After(l.pausedUntil) {
		l.pausedUntil = until
	}
	l.arm(l.clock.Now())
}

// Stats reports requests sent in the current window and requests queued.
func (l *Limiter) Stats() (used, queued int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.prune(l.clock.Now())
	return len(l.history), l.queued()
}

func (l *Limiter) prune(now time.Time) {
	cut := 0
	for cut < len(l.history) && !l.history[cut].Add(l.window).After(now) {
		cut++
	}
	if cut > 0 {
		l.history = append(l.history[:0], l.history[cut:]...)
	}
}

func (l *Limiter) hasCapacity(now time.Time) bool {
	return len(l.history) < l.limit && !now.Before(l.pausedUntil)
}

func (l *Limiter) queued() int {
	n := 0
	for _, q := range l.queues {
		n += len(q)
	}
	return n
}

func (l *Limiter) remove(p Priority, w *waiter) {
	q := l.queues[p]
	for i, x := range q {
		if x == w {
			l.queues[p] = append(q[:i], q[i+1:]...)
			return
		}
	}
}

func (l *Limiter) popNext() *waiter {
	for p := numPriorities - 1; p >= 0; p-- {
		if q := l.queues[p]; len(q) > 0 {
			w := q[0]
			l.queues[p] = q[1:]
			return w
		}
	}
	return nil
}

// dispatch grants capacity to waiters. Caller holds mu.
func (l *Limiter) dispatch(now time.Time) {
	l.prune(now)
	for l.hasCapacity(now) {
		w := l.popNext()
		if w == nil {
			break
		}
		l.history = append(l.history, now)
		w.granted = true
		close(w.ch)
	}
	l.arm(now)
}

// arm schedules the next dispatch if anyone is waiting. Caller holds mu.
func (l *Limiter) arm(now time.Time) {
	if l.timerArmed || l.queued() == 0 {
		return
	}
	next := now
	if len(l.history) >= l.limit {
		next = l.history[len(l.history)-l.limit].Add(l.window)
	}
	if l.pausedUntil.After(next) {
		next = l.pausedUntil
	}
	l.timerArmed = true
	l.clock.AfterFunc(next.Sub(now), func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.timerArmed = false
		l.dispatch(l.clock.Now())
	})
}
