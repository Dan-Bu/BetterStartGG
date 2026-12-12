package actions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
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
	// custom answers an operation itself (data, true), before the default.
	custom func(op string, vars map[string]any) (map[string]any, bool)
	setIDs []string // setId of every mutation, in order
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
	if id != "" && req.Op != "SetByID" {
		f.setIDs = append(f.setIDs, id)
	}
	if f.custom != nil {
		if data, ok := f.custom(req.Op, req.Vars); ok {
			_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
			return
		}
	}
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
		"AssignStation": "assignStation",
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
	deny  map[string]bool // sessions whose login start.gg refuses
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
	deny := map[string]bool{}
	svc := New(st, p, live.NewHub(), func(_ context.Context, session string) (*startgg.Client, error) {
		if deny[session] {
			return nil, errors.New("login refused")
		}
		return client, nil
	})
	if err := p.StoreSets(context.Background(), "g1", sets); err != nil {
		t.Fatal(err)
	}
	return &env{svc: svc, store: st, poll: p, fake: fake, sets: sets, deny: deny}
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

func names(s startgg.SetFields) []string {
	var out []string
	for _, sl := range s.Slots {
		if sl != nil && sl.Entrant != nil && sl.Entrant.Name != nil {
			out = append(out, *sl.Entrant.Name)
		}
	}
	return out
}

// Offline: a report advances both players at once (winner to the next
// winners set, loser through two bye sets into losers), and a lagging poll
// does not take them out again.
func TestReportAdvancesBracketOffline(t *testing.T) {
	e := setup(t)
	e.fake.down = true
	ctx := context.Background()
	if _, err := e.svc.Do(ctx, to, Request{Kind: KindReport, GroupID: "g1", Identifier: "A",
		Report: &ReportPayload{WinnerID: gryphon, Scores: map[string]int{gryphon: 2, rat: 0}}}); err != nil {
		t.Fatal(err)
	}
	check := func(when string) {
		t.Helper()
		if n := names(e.state(t, "C")); len(n) != 2 || n[1] != "Gryphon" {
			t.Fatalf("%s: winners semi C has %v, want Fox vs Gryphon", when, n)
		}
		if n := names(e.state(t, "H")); len(n) != 1 || n[0] != "Rat" {
			t.Fatalf("%s: losers quarter H has %v, want Rat", when, n)
		}
		for _, bye := range []string{"S", "V"} {
			if s := e.state(t, bye); deref(s.State) != startgg.SetStateCompleted {
				t.Fatalf("%s: bye set %s not completed", when, bye)
			}
		}
	}
	check("after report")

	// start.gg lags: a poll still shows the whole group untouched.
	if err := e.poll.StoreSets(ctx, "g1", e.sets); err != nil {
		t.Fatal(err)
	}
	check("after stale poll")

	// Reset A: everything that followed is cleared again.
	if _, err := e.svc.Do(ctx, to, Request{Kind: KindReset, GroupID: "g1", Identifier: "A"}); err != nil {
		t.Fatal(err)
	}
	if n := names(e.state(t, "C")); len(n) != 1 {
		t.Fatalf("after reset C has %v", n)
	}
	if n := names(e.state(t, "H")); len(n) != 0 {
		t.Fatalf("after reset H has %v", n)
	}
}

// A player whose login start.gg refuses must not block the queue; the TO
// can then send the report with their own login.
func TestRefusedPlayerLoginDoesNotBlockQueue(t *testing.T) {
	e := setup(t)
	e.deny["player"] = true
	e.fake.mutate = func(op string, s map[string]any) {
		switch op {
		case "ReportBracketSet":
			s["state"], s["winnerId"] = float64(startgg.SetStateCompleted), float64(25484734)
		case "MarkSetCalled":
			s["state"] = float64(startgg.SetStateCalled)
		}
	}
	ctx := context.Background()
	player := Actor{Session: "player", Name: "Gryphon"}
	rep, err := e.svc.Do(ctx, player, Request{Kind: KindReport, GroupID: "g1", Identifier: "A",
		Report: &ReportPayload{WinnerID: gryphon}})
	if err != nil {
		t.Fatal(err)
	}
	call, _ := e.svc.Do(ctx, to, Request{Kind: KindCall, GroupID: "g1", Identifier: "B"})
	e.drain(t)

	if it, _ := e.store.OutboxByID(ctx, rep.ID); it.Status != store.OutboxFailed {
		t.Fatalf("player report: %s (%s)", it.Status, it.LastError)
	}
	if it, _ := e.store.OutboxByID(ctx, call.ID); it.Status != store.OutboxDone {
		t.Fatalf("TO call behind it: %s", it.Status)
	}
	// The failed report still shows in the bracket.
	if n := names(e.state(t, "C")); len(n) != 2 {
		t.Fatalf("local progress lost while failed: C has %v", n)
	}
	// A lagging poll does not undo it either.
	_ = e.poll.StoreSets(ctx, "g1", e.sets)
	if s := e.state(t, "A"); deref(s.State) != startgg.SetStateCompleted {
		t.Fatal("poll undid the failed report locally")
	}

	// TO retries: sent with the TO's login, as a normal report (start.gg
	// has no result yet).
	if err := e.svc.Resolve(ctx, to, rep.ID, true); err != nil {
		t.Fatal(err)
	}
	e.drain(t)
	it, _ := e.store.OutboxByID(ctx, rep.ID)
	if it.Status != store.OutboxDone || it.ActorName != "Gryphon (approved by TO)" {
		t.Fatalf("after retry: %s by %q (%s)", it.Status, it.ActorName, it.LastError)
	}
	calls := e.fake.callList()
	if last := calls[len(calls)-1]; last != "ReportBracketSet" {
		t.Fatalf("retry used %v", calls)
	}
}

func TestAssignStation(t *testing.T) {
	e := setup(t)
	e.fake.mutate = func(op string, s map[string]any) {
		if op == "AssignStation" {
			s["station"] = map[string]any{"id": "77", "number": 3}
		}
	}
	ctx := context.Background()
	it, err := e.svc.Do(ctx, to, Request{Kind: KindStation, GroupID: "g1", Identifier: "A",
		Station: &StationPayload{StationID: "77", Number: 3}})
	if err != nil {
		t.Fatal(err)
	}
	if st := e.state(t, "A").Station; st == nil || deref(st.Number) != 3 {
		t.Fatalf("station not shown locally: %+v", st)
	}
	e.drain(t)
	if cur, _ := e.store.OutboxByID(ctx, it.ID); cur.Status != store.OutboxDone {
		t.Fatalf("status %s (%s)", cur.Status, cur.LastError)
	}
}

// The first call on an unstarted group starts it on start.gg and its sets get
// real IDs. Later actions of the batch must use those, even while our copy
// (and start.gg's first reads) still show preview IDs.
func TestCallsOnUnstartedGroupUseRealIDs(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	raw, _ := os.ReadFile(fixture)
	var plain []map[string]any
	_ = json.Unmarshal(raw, &plain)
	var preview, real []map[string]any
	for _, x := range plain[:2] { // A and B: round 1, both players known
		p := map[string]any{}
		for k, v := range x {
			p[k] = v
		}
		p["id"] = "preview_9_" + x["identifier"].(string)
		r := map[string]any{}
		for k, v := range p {
			r[k] = v
		}
		r["id"] = "900" + x["identifier"].(string)
		preview, real = append(preview, p), append(real, r)
		e.fake.current[p["id"].(string)] = p
		e.fake.current[r["id"].(string)] = r
	}
	started, lag := false, 1 // start.gg shows preview IDs once more after starting
	e.fake.mutate = func(op string, set map[string]any) {
		if op == "MarkSetCalled" {
			started = true
			set["state"] = float64(startgg.SetStateCalled)
		}
	}
	e.fake.custom = func(op string, _ map[string]any) (map[string]any, bool) {
		if op != "PhaseGroupSets" {
			return nil, false
		}
		nodes := preview
		if started && lag == 0 {
			nodes = real
		} else if started {
			lag--
		}
		return map[string]any{"phaseGroup": map[string]any{"id": "g2", "state": 1, "sets": map[string]any{
			"pageInfo": map[string]any{"total": len(nodes), "totalPages": 1}, "nodes": nodes,
		}}}, true
	}
	b, _ := json.Marshal(preview)
	var sets []*startgg.SetFields
	_ = json.Unmarshal(b, &sets)
	if err := e.poll.StoreSets(ctx, "g2", sets); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"A", "B"} {
		if _, err := e.svc.Do(ctx, to, Request{Kind: KindCall, GroupID: "g2", Identifier: id}); err != nil {
			t.Fatal(err)
		}
	}
	e.drain(t)
	e.fake.mu.Lock()
	defer e.fake.mu.Unlock()
	if got := strings.Join(e.fake.setIDs, ","); got != "preview_9_A,900B" {
		t.Fatalf("mutations went to %s, want preview_9_A,900B", got)
	}
}

// fakeSetFlow makes the fake change sets the way start.gg does for call,
// start, station and reset (reset also takes the station away).
func (e *env) fakeSetFlow() {
	e.fake.mutate = func(op string, s map[string]any) {
		switch op {
		case "MarkSetCalled":
			s["state"] = float64(startgg.SetStateCalled)
		case "MarkSetInProgress":
			s["state"] = float64(startgg.SetStateInProgress)
		case "AssignStation":
			s["station"] = map[string]any{"id": "77", "number": 3}
		case "ResetSet":
			s["state"] = float64(startgg.SetStateCreated)
			delete(s, "station")
		}
	}
}

func TestUnstartAndUncall(t *testing.T) {
	e := setup(t)
	e.fakeSetFlow()
	ctx := context.Background()
	for _, r := range []Request{
		{Kind: KindCall, GroupID: "g1", Identifier: "A"},
		{Kind: KindStation, GroupID: "g1", Identifier: "A", Station: &StationPayload{StationID: "77", Number: 3}},
		{Kind: KindStart, GroupID: "g1", Identifier: "A"},
	} {
		if _, err := e.svc.Do(ctx, to, r); err != nil {
			t.Fatal(err)
		}
	}
	e.drain(t)
	// Uncall needs a called set.
	if _, err := e.svc.Do(ctx, to, Request{Kind: KindUncall, GroupID: "g1", Identifier: "A"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("uncall of a running set: %v", err)
	}

	// Playing → called: back on its station.
	before := len(e.fake.callList())
	it, err := e.svc.Do(ctx, to, Request{Kind: KindUnstart, GroupID: "g1", Identifier: "A"})
	if err != nil {
		t.Fatal(err)
	}
	if s := e.state(t, "A"); deref(s.State) != startgg.SetStateCalled || s.StartedAt != nil {
		t.Fatalf("local state %d, started %v", deref(s.State), s.StartedAt)
	}
	e.drain(t)
	if cur, _ := e.store.OutboxByID(ctx, it.ID); cur.Status != store.OutboxDone {
		t.Fatalf("status %s (%s)", cur.Status, cur.LastError)
	}
	if got := e.fake.callList()[before:]; fmt.Sprint(got) != "[SetByID ResetSet MarkSetCalled AssignStation]" {
		t.Fatalf("calls %v", got)
	}
	if s := e.state(t, "A"); deref(s.State) != startgg.SetStateCalled || s.Station == nil || deref(s.Station.Number) != 3 {
		t.Fatalf("after unstart: state %d station %+v", deref(s.State), s.Station)
	}

	// Called → ready to call.
	if _, err := e.svc.Do(ctx, to, Request{Kind: KindUncall, GroupID: "g1", Identifier: "A"}); err != nil {
		t.Fatal(err)
	}
	e.drain(t)
	if s := e.state(t, "A"); deref(s.State) != startgg.SetStateCreated {
		t.Fatalf("after uncall: state %d", deref(s.State))
	}
}

// A result reported on start.gg meanwhile is never reset away.
func TestUnstartKeepsRemoteResult(t *testing.T) {
	e := setup(t)
	e.fakeSetFlow()
	ctx := context.Background()
	if _, err := e.svc.Do(ctx, to, Request{Kind: KindStart, GroupID: "g1", Identifier: "A"}); err != nil {
		t.Fatal(err)
	}
	e.drain(t)
	id := e.state(t, "A").Id
	e.fake.mu.Lock()
	e.fake.current[string(*id)]["state"] = float64(startgg.SetStateCompleted)
	e.fake.mu.Unlock()

	it, err := e.svc.Do(ctx, to, Request{Kind: KindUnstart, GroupID: "g1", Identifier: "A"})
	if err != nil {
		t.Fatal(err)
	}
	e.drain(t)
	if cur, _ := e.store.OutboxByID(ctx, it.ID); cur.Status != store.OutboxFailed {
		t.Fatalf("status %s, want failed", cur.Status)
	}
	for _, c := range e.fake.callList() {
		if c == "ResetSet" {
			t.Fatal("reset a set start.gg shows as completed")
		}
	}
}

// A group starts while a set still has a queued action: start.gg now reports
// real IDs. The held set keeps its local state but must take its real ID, and
// the sets pointing at it must find it, or the bracket view falls apart.
func TestHeldSetTakesRealIDsWhenGroupStarts(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	raw, _ := os.ReadFile(fixture)
	var plain []map[string]any
	_ = json.Unmarshal(raw, &plain)
	build := func(prefix string) []*startgg.SetFields {
		var out []map[string]any
		for _, x := range plain[:2] { // A and B: round 1
			c := map[string]any{}
			for k, v := range x {
				c[k] = v
			}
			c["id"] = prefix + x["identifier"].(string)
			c["state"] = float64(startgg.SetStateCreated)
			out = append(out, c)
		}
		out = append(out, map[string]any{
			"id": prefix + "C", "identifier": "C", "round": 2, "state": 1,
			"slots": []any{
				map[string]any{"slotIndex": 0, "prereqType": "set", "prereqId": prefix + "A", "prereqPlacement": 1},
				map[string]any{"slotIndex": 1, "prereqType": "set", "prereqId": prefix + "B", "prereqPlacement": 1},
			},
		})
		b, _ := json.Marshal(out)
		var sets []*startgg.SetFields
		_ = json.Unmarshal(b, &sets)
		return sets
	}
	if err := e.poll.StoreSets(ctx, "g2", build("preview_9_")); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Do(ctx, to, Request{Kind: KindCall, GroupID: "g2", Identifier: "A"}); err != nil {
		t.Fatal(err)
	}
	// Not sent yet (no worker); start.gg's poll already shows real IDs.
	if err := e.poll.StoreSets(ctx, "g2", build("900")); err != nil {
		t.Fatal(err)
	}
	get := func(ident string) (store.SetRow, startgg.SetFields) {
		row, err := e.store.GetSet(ctx, "g2", ident)
		if err != nil {
			t.Fatal(err)
		}
		var s startgg.SetFields
		_ = json.Unmarshal(row.Data, &s)
		return row, s
	}
	rowA, a := get("A")
	if rowA.ID != "900A" || string(*a.Id) != "900A" {
		t.Fatalf("held set A has ID %s / %s, want 900A", rowA.ID, *a.Id)
	}
	if deref(a.State) != startgg.SetStateCalled {
		t.Fatalf("held set A lost its local call: state %d", deref(a.State))
	}
	_, c := get("C")
	if got := *c.Slots[0].PrereqId; got != "900A" {
		t.Fatalf("C points at %s, want 900A", got)
	}
}
