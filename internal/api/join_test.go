package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Dan-Bu/BetterStartGG/internal/auth"
	"github.com/Dan-Bu/BetterStartGG/internal/ladder"
	"github.com/Dan-Bu/BetterStartGG/internal/live"
	"github.com/Dan-Bu/BetterStartGG/internal/store"
	"github.com/Dan-Bu/BetterStartGG/internal/syncer"
	"github.com/Dan-Bu/BetterStartGG/internal/tunnel"
)

// fakeRegistration answers like start.gg: only an organizer's token (here the
// developer token "dev") may make registration tokens.
type fakeRegistration struct {
	mu       sync.Mutex
	open     bool
	ops      []string // "op as token"
	register int
}

func (f *fakeRegistration) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Op string `json:"operationName"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	tok := r.Header.Get("Authorization")[len("Bearer "):]
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ops = append(f.ops, req.Op+" as "+tok)
	var data any
	switch req.Op {
	case "TournamentOverview":
		data = map[string]any{"tournament": map[string]any{"id": "1", "slug": "tournament/t", "name": "T",
			"events": []any{map[string]any{"id": "e1", "name": "T8", "state": "CREATED"}}}}
	case "RegistrationOpen":
		data = map[string]any{"tournament": map[string]any{"isRegistrationOpen": f.open}}
	case "GenerateRegistrationToken":
		if tok != "dev" {
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"generateRegistrationToken": nil},
				"errors": []any{map[string]any{"message": "You do not have permission to edit this entity"}}})
			return
		}
		data = map[string]any{"generateRegistrationToken": "0123456789abcdef"}
	case "RegisterForTournament":
		f.register++
		data = map[string]any{"registerForTournament": map[string]any{"id": "p1", "gamerTag": "Pat",
			"user": map[string]any{"id": "u9"}, "entrants": []any{map[string]any{"id": "en1", "event": map[string]any{"id": "e1"}}}}}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
}

func TestJoinFallsBackToTOLogin(t *testing.T) {
	fake := &fakeRegistration{}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "j.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	a, err := auth.New(ctx, st, auth.Options{DevToken: "dev", APIEndpoint: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	hub := live.NewHub()
	poller := syncer.New(ctx, a.PollClient(), st, hub)
	if _, err := poller.Configure(ctx, syncer.Config{TournamentSlug: "tournament/t", EventIDs: []string{"e1"}}); err != nil {
		t.Fatal(err)
	}
	l, err := ladder.New(ctx, st, hub, ladder.Options{})
	if err != nil {
		t.Fatal(err)
	}
	s := New(Deps{Store: st, Hub: hub, Auth: a, Ladder: l, Poller: poller, Tunnel: tunnel.New(tunnel.Options{})})
	sum := sha256.Sum256([]byte("player-cookie"))
	if err := st.CreateSession(ctx, store.Session{IDHash: hex.EncodeToString(sum[:]), UserID: "u9", GamerTag: "Pat",
		AccessToken: "player", ExpiresAt: time.Now().Add(7 * 24 * time.Hour).Unix()}); err != nil {
		t.Fatal(err)
	}
	cookie := map[string]string{"Cookie": auth.SessionCookie + "=player-cookie"}
	visitor := map[string]string{"Cookie": cookie["Cookie"], "Cf-Connecting-Ip": "203.0.113.9"}
	body := `{"eventIds":["e1"]}`

	// Venue Wi-Fi: the player's login is refused, the TO's signs them up.
	if rec := do(s, "POST", "/api/join", body, cookie); rec.Code != http.StatusOK {
		t.Fatalf("lan join: %d %s", rec.Code, rec.Body)
	}
	// Internet, registration closed: refused, nobody registered.
	if rec := do(s.PublicHandler(), "POST", "/api/join", body, visitor); rec.Code != http.StatusForbidden {
		t.Fatalf("tunnel join while closed: %d %s", rec.Code, rec.Body)
	}
	if fake.register != 1 {
		t.Fatalf("registered %d times", fake.register)
	}
	// Internet, registration open: the TO's login signs them up.
	fake.open = true
	if rec := do(s.PublicHandler(), "POST", "/api/join", body, visitor); rec.Code != http.StatusOK {
		t.Fatalf("tunnel join while open: %d %s", rec.Code, rec.Body)
	}
	if fake.register != 2 {
		t.Fatalf("registered %d times; ops %v", fake.register, fake.ops)
	}
}
