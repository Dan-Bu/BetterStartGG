package actions

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Dan-Bu/BetterStartGG/internal/live"
	"github.com/Dan-Bu/BetterStartGG/internal/startgg"
	"github.com/Dan-Bu/BetterStartGG/internal/store"
	"github.com/Dan-Bu/BetterStartGG/internal/syncer"
)

// Real sets of a 6-player double elimination bracket (shared with the UI tests).
const fixture = "../../web/src/app/bracket/fixtures/double-elim-6.json"

// Set A of the fixture: Gryphon (25484734) vs Rat (25484737).
const (
	gryphon = "25484734"
	rat     = "25484737"
)

// fakeStartGG answers GraphQL mutations like start.gg would, recording calls.
type fakeStartGG struct {
	mu      sync.Mutex
	calls   []string
	down    bool                                // simulate no internet
	current map[string]map[string]any           // set ID → set JSON
	mutate  func(op string, set map[string]any) // how the op changes the set
}

func (f *fakeStartGG) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		// Hijack and drop: looks like a network failure.
		hj, _ := w.(http.Hijacker)
		c, _, _ := hj.Hijack()
		c.Close()
		return
	}
	var req struct {
		Op   string         `json:"operationName"`
		Vars map[string]any `json:"variables"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	f.calls = append(f.calls, req.Op)
	id, _ := req.Vars["setId"].(string)
	if id == "" {
		id, _ = req.Vars["id"].(string)
	}
	set := f.current[id]
	if req.Op != "SetByID" && f.mutate != nil {
		f.mutate(req.Op, set)
		set["updatedAt"] = set["updatedAt"].(float64) + 10
	}
	field := map[string]string{
		"MarkSetCalled": "markSetCalled", "MarkSetInProgress": "markSetInProgress",
		"ResetSet": "resetSet", "UpdateBracketSet": "updateBracketSet", "SetByID": "set",
	}[req.Op]
	var data map[string]any
	if req.Op == "ReportBracketSet" {
		data = map[string]any{"reportBracketSet": []any{set}}
	} else {
		data = map[string]any{field: set}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
}

func (f *fakeStartGG) callList() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

type env struct {
	svc   *Service
	store *store.Store
	poll  *syncer.Poller
	fake  *fakeStartGG
	sets  []*startgg.SetFields
}

func setup(t *testing.T) *env {
	t.Helper()
	raw, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	var sets []*startgg.SetFields
	if err := json.Unmarshal(raw, &sets); err != nil {
		t.Fatal(err)
	}
	var plain []map[string]any
	_ = json.Unmarshal(raw, &plain)
	fake := &fakeStartGG{current: map[string]map[string]any{}}
	for _, s := range plain {
		fake.current[s["id"].(string)] = s
	}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)

	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	client := startgg.New(startgg.StaticToken("x"), startgg.Options{
		Endpoint: srv.URL, MaxRetries: -1, Backoff: func(int) time.Duration { return time.Millisecond },
	})
	p := syncer.New(context.Background(), client, st, live.NewHub())
	svc := New(st, p, live.NewHub(), func(context.Context, string) (*startgg.Client, error) { return client, nil })
	if err := p.StoreSets(context.Background(), "g1", sets); err != nil {
		t.Fatal(err)
	}
	return &env{svc: svc, store: st, poll: p, fake: fake, sets: sets}
}

var to = Actor{Session: "dev", Name: "TO", Device: "test"}

func (e *env) state(t *testing.T, ident string) startgg.SetFields {
	t.Helper()
	row, err := e.store.GetSet(context.Background(), "g1", ident)
	if err != nil {
		t.Fatal(err)
	}
	var s startgg.SetFields
	_ = json.Unmarshal(row.Data, &s)
	return s
}

// drain runs the worker until the outbox has nothing pending.
func (e *env) drain(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.svc.Run(ctx); close(done) }()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := e.store.NextPending(context.Background()); errors.Is(err, store.ErrNotFound) {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			<-done
			t.Fatal("outbox did not drain")
		}
		e.svc.Wake()
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
}

func TestCallIsLocalFirstThenSent(t *testing.T) {
	e := setup(t)
	e.fake.mutate = func(op string, s map[string]any) {
		if op == "MarkSetCalled" {
			s["state"] = float64(startgg.SetStateCalled)
		}
	}
	ctx := context.Background()
	it, err := e.svc.Do(ctx, to, Request{Kind: KindCall, GroupID: "g1", Identifier: "A"})
	if err != nil {
		t.Fatal(err)
	}
	if got := deref(e.state(t, "A").State); got != startgg.SetStateCalled {
		t.Fatalf("local state %d, want called right away", got)
	}
	e.drain(t)
	done, _ := e.store.OutboxByID(ctx, it.ID)
	if done.Status != store.OutboxDone {
		t.Fatalf("status %s (%s)", done.Status, done.LastError)
	}
	if calls := e.fake.callList(); len(calls) != 1 || calls[0] != "MarkSetCalled" {
		t.Fatalf("calls %v", calls)
	}
	// Calling again is refused: the set is no longer waiting.
	if _, err := e.svc.Do(ctx, to, Request{Kind: KindCall, GroupID: "g1", Identifier: "A"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("second call: %v", err)
	}
}

func TestReportOfflineIsNotSentTwice(t *testing.T) {
	e := setup(t)
	e.fake.mutate = func(op string, s map[string]any) {
		if op == "ReportBracketSet" {
			s["state"] = float64(startgg.SetStateCompleted)
			s["winnerId"] = float64(25484734)
		}
	}
	ctx := context.Background()
	it, err := e.svc.Do(ctx, to, Request{Kind: KindReport, GroupID: "g1", Identifier: "A",
		Report: &ReportPayload{WinnerID: gryphon, Scores: map[string]int{gryphon: 2, rat: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	local := e.state(t, "A")
	if deref(local.State) != startgg.SetStateCompleted || deref(local.WinnerId) != 25484734 {
		t.Fatalf("local result not applied: %+v", local)
	}

	// The internet is down: the action stays pending with an attempt counted.
	e.fake.down = true
	ctx2, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	e.svc.Run(ctx2)
	cancel()
	cur, _ := e.store.OutboxByID(ctx, it.ID)
	if cur.Status != store.OutboxPending || cur.Attempts == 0 {
		t.Fatalf("offline: %+v", cur)
	}

	// Meanwhile the report reached start.gg after all (request was sent,
	// answer was lost). Back online, the worker checks before resending.
	e.fake.mu.Lock()
	e.fake.down = false
	e.fake.mutate("ReportBracketSet", e.fake.current["110947403"])
	e.fake.mu.Unlock()
	e.drain(t)

	for _, c := range e.fake.callList() {
		if c == "ReportBracketSet" {
			t.Fatalf("reported twice: %v", e.fake.callList())
		}
	}
	cur, _ = e.store.OutboxByID(ctx, it.ID)
	if cur.Status != store.OutboxDone {
		t.Fatalf("status %s", cur.Status)
	}
}

func TestRemoteDifferentWinnerIsConflict(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	it, err := e.svc.Do(ctx, to, Request{Kind: KindReport, GroupID: "g1", Identifier: "A",
		Report: &ReportPayload{WinnerID: gryphon}})
	if err != nil {
		t.Fatal(err)
	}
	// A poll shows the set reported in the start.gg app, Rat winning.
	remote := *e.sets[0]
	remote.State = ptr(startgg.SetStateCompleted)
	remote.WinnerId = ptr(25484737)
	remote.UpdatedAt = ptr(deref(remote.UpdatedAt) + 30)
	if err := e.poll.StoreSets(ctx, "g1", []*startgg.SetFields{&remote}); err != nil {
		t.Fatal(err)
	}
	cur, _ := e.store.OutboxByID(ctx, it.ID)
	if cur.Status != store.OutboxConflict {
		t.Fatalf("status %s, want conflict", cur.Status)
	}
	// Local result is kept until the TO decides.
	if w := deref(e.state(t, "A").WinnerId); w != 25484734 {
		t.Fatalf("local winner overwritten: %d", w)
	}
	// TO discards ours: the action is cancelled.
	if err := e.svc.Resolve(ctx, to, it.ID, false); err != nil {
		t.Fatal(err)
	}
	cur, _ = e.store.OutboxByID(ctx, it.ID)
	if cur.Status != store.OutboxCancelled {
		t.Fatalf("status %s, want cancelled", cur.Status)
	}
}

func TestRemoteSameResultCompletesAction(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	it, _ := e.svc.Do(ctx, to, Request{Kind: KindStart, GroupID: "g1", Identifier: "A"})
	remote := *e.sets[0]
	remote.State = ptr(startgg.SetStateInProgress)
	remote.UpdatedAt = ptr(deref(remote.UpdatedAt) + 30)
	_ = e.poll.StoreSets(ctx, "g1", []*startgg.SetFields{&remote})
	cur, _ := e.store.OutboxByID(ctx, it.ID)
	if cur.Status != store.OutboxDone {
		t.Fatalf("status %s, want done", cur.Status)
	}
}

func TestStaleRemoteDoesNotUndoLocal(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	_, _ = e.svc.Do(ctx, to, Request{Kind: KindCall, GroupID: "g1", Identifier: "A"})
	// start.gg's read lags: it still shows the set waiting.
	_ = e.poll.StoreSets(ctx, "g1", []*startgg.SetFields{e.sets[0]})
	if s := deref(e.state(t, "A").State); s != startgg.SetStateCalled {
		t.Fatalf("stale poll undid the call: state %d", s)
	}
}

func TestValidate(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	cases := []Request{
		{Kind: "explode", GroupID: "g1", Identifier: "A"},
		{Kind: KindReset, GroupID: "g1", Identifier: "A"},                                         // nothing to reset
		{Kind: KindReport, GroupID: "g1", Identifier: "A"},                                        // no result
		{Kind: KindReport, GroupID: "g1", Identifier: "A", Report: &ReportPayload{WinnerID: "1"}}, // not in set
		{Kind: KindCall, GroupID: "g1", Identifier: "nope"},                                       // unknown set
		{Kind: KindReport, GroupID: "g1", Identifier: "A", Report: &ReportPayload{WinnerID: gryphon, Scores: map[string]int{"9": 1}}},
	}
	for _, c := range cases {
		if _, err := e.svc.Do(ctx, to, c); !errors.Is(err, ErrInvalid) {
			t.Errorf("%+v: got %v, want ErrInvalid", c, err)
		}
	}
}

func TestGameData(t *testing.T) {
	e := setup(t)
	row, _ := e.store.GetSet(context.Background(), "g1", "A")
	games := gameData(&ReportPayload{WinnerID: gryphon, Scores: map[string]int{gryphon: 2, rat: 1}}, row.Data)
	if len(games) != 3 {
		t.Fatalf("%d games", len(games))
	}
	want := []string{rat, gryphon, gryphon}
	for i, g := range games {
		if string(*g.WinnerId) != want[i] || g.GameNum != i+1 {
			t.Fatalf("game %d: %s #%d", i, *g.WinnerId, g.GameNum)
		}
	}
	if gameData(&ReportPayload{WinnerID: gryphon, IsDQ: true, Scores: map[string]int{gryphon: 2}}, row.Data) != nil {
		t.Fatal("DQ must not send games")
	}
}
