package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Dan-Bu/BetterStartGG/internal/auth"
	"github.com/Dan-Bu/BetterStartGG/internal/ladder"
	"github.com/Dan-Bu/BetterStartGG/internal/live"
	"github.com/Dan-Bu/BetterStartGG/internal/store"
	"github.com/Dan-Bu/BetterStartGG/internal/tunnel"
)

// newPublicTest builds a server with the developer token configured: on the
// laptop that counts as TO, so the tunnel must strip it.
func newPublicTest(t *testing.T) *Server {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ctx := context.Background()
	a, err := auth.New(ctx, st, auth.Options{DevToken: "dev"})
	if err != nil {
		t.Fatal(err)
	}
	hub := live.NewHub()
	l, err := ladder.New(ctx, st, hub, ladder.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return New(Deps{Store: st, Hub: hub, Auth: a, Ladder: l, Tunnel: tunnel.New(tunnel.Options{})})
}

// do sends a request as cloudflared would: from loopback, with the
// visitor's address in Cf-Connecting-Ip.
func do(h http.Handler, method, target, body string, hdr map[string]string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	r.RemoteAddr = "127.0.0.1:50000"
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

func TestTunnelBlocksTORoutes(t *testing.T) {
	s := newPublicTest(t)
	pub := s.PublicHandler()
	visitor := map[string]string{"Cf-Connecting-Ip": "203.0.113.9"}

	// On the laptop the dev token is TO: ladders can be created.
	if rec := do(s, "POST", "/api/ladders", `{"name":"SF6","open":true}`, nil); rec.Code != http.StatusOK {
		t.Fatalf("laptop create: %d %s", rec.Code, rec.Body)
	}
	for _, c := range []struct{ method, path string }{
		{"POST", "/api/ladders"},
		{"GET", "/api/setup/oauth"},
		{"GET", "/api/outbox"},
		{"GET", "/api/audit"},
		{"POST", "/api/tunnel"},
		{"GET", "/api/stream"},
		{"POST", "/api/ladder/matches/1/resolve"},
		{"POST", "/api/ladder/matches/1/undo"},
		{"POST", "/api/ladders/1/reset"},
		{"POST", "/api/actions"}, // bracket results: start.gg app only
		{"PUT", "/api/events/1/auto"},
		{"PUT", "/api/stations/1/event"},
		{"POST", "/api/schedule/release"},
	} {
		if rec := do(pub, c.method, c.path, `{}`, visitor); rec.Code != http.StatusNotFound {
			t.Errorf("%s %s through tunnel: %d", c.method, c.path, rec.Code)
		}
	}
	// A spoofed loopback header does not make it the laptop.
	if rec := do(pub, "GET", "/api/setup/oauth", "", map[string]string{"Cf-Connecting-Ip": "127.0.0.1"}); rec.Code != http.StatusNotFound {
		t.Errorf("spoofed loopback: %d", rec.Code)
	}

	var info struct {
		IsLocal, IsPublic bool
	}
	rec := do(pub, "GET", "/api/info", "", visitor)
	_ = json.Unmarshal(rec.Body.Bytes(), &info)
	if info.IsLocal || !info.IsPublic {
		t.Fatalf("info through tunnel: %s", rec.Body)
	}
	// The developer token never applies through the tunnel.
	rec = do(pub, "GET", "/api/me", "", visitor)
	if strings.Contains(rec.Body.String(), `"isTO":true`) || strings.Contains(rec.Body.String(), `"dev":true`) {
		t.Fatalf("me through tunnel: %s", rec.Body)
	}
	if rec := do(pub, "POST", "/api/ladder/1/queue", `{}`, visitor); rec.Code != http.StatusUnauthorized {
		t.Fatalf("queue without login: %d %s", rec.Code, rec.Body)
	}
	// Read-only ladder state is public.
	if rec := do(pub, "GET", "/api/ladder", "", visitor); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"SF6"`) {
		t.Fatalf("ladder state: %d %s", rec.Code, rec.Body)
	}
}

func TestTunnelOriginCheck(t *testing.T) {
	s := newPublicTest(t)
	pub := s.PublicHandler()
	// No tunnel URL known: any Origin on a state change is refused.
	rec := do(pub, "POST", "/auth/logout", "", map[string]string{"Cf-Connecting-Ip": "203.0.113.9", "Origin": "https://evil.example"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-site through tunnel: %d", rec.Code)
	}
}

func TestUpdatesLongPoll(t *testing.T) {
	s := newPublicTest(t)
	s.Hub.Publish("notice", map[string]string{"text": "hi"})
	rec := do(s, "GET", "/api/updates?since=0", "", nil)
	var res updatesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil || res.Reset || res.Seq != 1 || len(res.Events) != 1 || res.Events[0].Type != "notice" {
		t.Fatalf("updates: %s", rec.Body)
	}
}

func TestLimiter(t *testing.T) {
	l := newLimiter(1, 3)
	n := 0
	for i := 0; i < 10; i++ {
		if l.allow("a") {
			n++
		}
	}
	if n != 3 || !l.allow("b") {
		t.Fatalf("allowed %d", n)
	}
}

// The login confirmation page posts a plain form; with no-referrer pages
// browsers send "Origin: null", so Sec-Fetch-Site decides.
func TestOriginNullFormPost(t *testing.T) {
	s := newPublicTest(t)
	post := func(hdr map[string]string) int {
		r := httptest.NewRequest("POST", "http://192.168.1.20:8420/auth/finish", strings.NewReader("t=x"))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.RemoteAddr = "192.168.1.55:5000"
		for k, v := range hdr {
			r.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, r)
		return rec.Code
	}
	// Passes the origin check (then fails: unknown login, 400).
	if code := post(map[string]string{"Origin": "null", "Sec-Fetch-Site": "same-origin"}); code != http.StatusBadRequest {
		t.Fatalf("same-origin form post: %d", code)
	}
	if code := post(map[string]string{"Origin": "http://192.168.1.20:8420"}); code != http.StatusBadRequest {
		t.Fatalf("own origin: %d", code)
	}
	for _, hdr := range []map[string]string{
		{"Origin": "null"},
		{"Origin": "null", "Sec-Fetch-Site": "cross-site"},
		{"Origin": "https://evil.example", "Sec-Fetch-Site": "same-origin"},
	} {
		if code := post(hdr); code != http.StatusForbidden {
			t.Fatalf("%v: %d", hdr, code)
		}
	}
}
