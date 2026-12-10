package api

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Dan-Bu/BetterStartGG/internal/live"
	"github.com/Dan-Bu/BetterStartGG/internal/public"
)

// SettingTunnel stores whether the internet tunnel is switched on.
const SettingTunnel = "tunnel.enabled"

// Routes reachable through the internet tunnel: what players need, and the
// read-only bracket views. Everything else (TO tools, setup) answers 404.
var publicRoutes = []string{
	"GET /api/health",
	"GET /api/info",
	"GET /api/qr",
	"GET /api/status",
	"GET /api/tournament",
	"GET /api/groups/{id}/sets",
	"GET /api/updates",
	"GET /api/me",
	"GET /auth/login",
	"GET /auth/callback",
	"POST /auth/logout",
	"POST /auth/finish",
	"POST /api/join",
	"GET /api/claims",
	"POST /api/claims",
	"POST /api/claims/confirm",
	"GET /api/ladder",
	"POST /api/ladder/{id}/queue",
	"DELETE /api/ladder/queue",
	"POST /api/ladder/matches/{id}/accept",
	"POST /api/ladder/matches/{id}/report",
	"POST /api/ladder/matches/{id}/confirm",
}

// maxPublicLongPolls keeps held requests well below the quick tunnel's
// limit of about 200 requests in flight.
const maxPublicLongPolls = 150

func (s *Server) initPublic() {
	s.limiter = newLimiter(20, 120) // per visitor: 20 requests/s, bursts of 120 (page load)
	s.publicMux = http.NewServeMux()
	for _, p := range publicRoutes {
		s.publicMux.Handle(p, s)
	}
	s.publicMux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/auth/") {
			writeError(w, http.StatusNotFound, "not available over the internet; use the venue Wi-Fi")
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		s.ServeHTTP(w, r) // the app's pages and files
	})
}

// PublicHandler serves the loopback port that only cloudflared talks to.
// Requests there are marked public, so they never count as the laptop and
// never act as TO, and their RemoteAddr is the visitor's address.
func (s *Server) PublicHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := net.ParseIP(strings.TrimSpace(r.Header.Get("Cf-Connecting-Ip")))
		if ip == nil || ip.IsLoopback() {
			ip = net.IPv4zero // never loopback, whatever the header says
		}
		r = r.WithContext(public.With(r.Context()))
		r.RemoteAddr = net.JoinHostPort(ip.String(), "0")
		if !s.limiter.allow(ip.String()) {
			w.Header().Set("Retry-After", "2")
			writeError(w, http.StatusTooManyRequests, "too many requests; slow down")
			return
		}
		s.publicMux.ServeHTTP(w, r)
	})
}

func (s *Server) publicURL() string {
	if s.Tunnel == nil {
		return ""
	}
	return s.Tunnel.URL()
}

// touch tells the ladder a player's device is still there.
func (s *Server) touch(userID string) {
	if userID != "" && s.Ladder != nil {
		s.Ladder.Touch(userID)
	}
}

// ---------------------------------------------------------------- updates

type updatesResponse struct {
	Seq    uint64       `json:"seq"`
	Reset  bool         `json:"reset"` // events hold the full state: drop what you had
	Events []live.Event `json:"events"`
}

// updates is long-polling for clients that cannot use SSE: it answers as
// soon as something happened after ?since=N, or after 25 s with nothing.
// Without since (or when the server restarted / too much was missed) it
// returns the full state.
func (s *Server) updates(w http.ResponseWriter, r *http.Request) {
	if id, ok := s.identify(r); ok && !id.Dev {
		s.touch(id.UserID)
	}
	raw := r.URL.Query().Get("since")
	since, err := strconv.ParseUint(raw, 10, 64)
	if raw == "" || err != nil {
		s.fullState(w, r)
		return
	}
	wait := 25 * time.Second
	if public.Is(r) {
		if s.longPolls.Add(1) > maxPublicLongPolls {
			wait = 0 // full: answer now, the client asks again a bit later
		}
		defer s.longPolls.Add(-1)
	}
	events, latest, complete := s.Hub.Wait(r.Context(), since, wait)
	if !complete {
		s.fullState(w, r)
		return
	}
	if events == nil {
		events = []live.Event{}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, updatesResponse{Seq: latest, Events: events})
}

func (s *Server) fullState(w http.ResponseWriter, r *http.Request) {
	seq := s.Hub.Seq() // before reading: anything newer comes with the next poll
	ev := func(typ string, v any) live.Event {
		b, _ := json.Marshal(v)
		return live.Event{Seq: seq, Type: typ, Data: b}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, updatesResponse{Seq: seq, Reset: true, Events: []live.Event{
		ev("status", s.Poller.Status()),
		ev("tournament", s.Poller.Snapshot()),
		ev("outbox", s.Actions.Snapshot(r.Context())),
		ev("claims", s.Actions.Claims(r.Context())),
		ev("ladder", s.Ladder.State()),
		ev("tunnel", s.Tunnel.Status()),
		ev("schedule", s.scheduleState()),
	}})
}

// ---------------------------------------------------------------- tunnel

func (s *Server) tunnelGet(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.Tunnel.Status())
}

func (s *Server) tunnelSet(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if err := s.Store.SetJSONSetting(r.Context(), SettingTunnel, body.Enabled); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	ctx := s.BaseCtx
	if ctx == nil {
		ctx = context.Background()
	}
	s.Tunnel.SetEnabled(ctx, body.Enabled)
	_ = s.Store.Audit(r.Context(), identityOf(r).Name, r.RemoteAddr, "tunnel", map[string]any{"enabled": body.Enabled})
	writeJSON(w, http.StatusOK, s.Tunnel.Status())
}

// ---------------------------------------------------------------- rate limit

// limiter is a token bucket per visitor address.
type limiter struct {
	rate, burst float64

	mu      sync.Mutex
	buckets map[string]*bucket
	swept   time.Time
}

type bucket struct {
	tokens float64
	at     time.Time
}

func newLimiter(rate, burst float64) *limiter {
	return &limiter{rate: rate, burst: burst, buckets: map[string]*bucket{}}
}

func (l *limiter) allow(key string) bool {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	if now.Sub(l.swept) > time.Minute {
		for k, b := range l.buckets {
			if now.Sub(b.at) > time.Minute {
				delete(l.buckets, k)
			}
		}
		l.swept = now
	}
	b := l.buckets[key]
	if b == nil {
		b = &bucket{tokens: l.burst, at: now}
		l.buckets[key] = b
	}
	b.tokens = min(l.burst, b.tokens+now.Sub(b.at).Seconds()*l.rate)
	b.at = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}
