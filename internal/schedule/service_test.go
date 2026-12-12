package schedule

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/Dan-Bu/BetterStartGG/internal/actions"
	"github.com/Dan-Bu/BetterStartGG/internal/live"
	"github.com/Dan-Bu/BetterStartGG/internal/startgg"
	"github.com/Dan-Bu/BetterStartGG/internal/store"
	"github.com/Dan-Bu/BetterStartGG/internal/syncer"
)

var to = actions.Actor{Session: "dev", Name: "TO", Device: "test"}

// env: one event (e1, group g1, a started 4-player double elimination
// where A and B are ready) and a second event e2 without sets; stations 1-3.
type env struct {
	svc   *Service
	store *store.Store
}

func setup(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	_ = st.SetJSONSetting(ctx, "sync.config", syncer.Config{TournamentSlug: "tournament/x", EventIDs: []string{"e1", "e2"}})
	var ov syncer.Overview
	_ = json.Unmarshal([]byte(`{"id":"1","events":[
		{"id":"e1","phases":[{"id":"p1","phaseGroups":{"nodes":[{"id":"g1"}]}}]},
		{"id":"e2","phases":[{"id":"p2","phaseGroups":{"nodes":[{"id":"g2"}]}}]}],
		"stations":{"nodes":[{"id":"s1","number":1},{"id":"s2","number":2},{"id":"s3","number":3}]}}`), &ov)
	_ = st.SetJSONSetting(ctx, "sync.overview", ov)

	hub := live.NewHub()
	p := syncer.New(ctx, nil, st, hub)
	a := actions.New(st, p, hub, nil)
	sets := doubleElim()
	players := map[string][2]string{"A": {"Wolf", "Rat"}, "B": {"Fox", "Cat"}}
	for i, s := range sets {
		s.State = ptrTo(startgg.SetStateCreated)
		if ps, ok := players[*s.Identifier]; ok {
			for j, n := range ps {
				id := startgg.ID(string(rune('1' + i*2 + j)))
				s.Slots = append(s.Slots, &startgg.SetFieldsSlotsSetSlot{Entrant: &startgg.SetFieldsSlotsSetSlotEntrant{Id: &id, Name: &n}})
			}
		}
	}
	if err := p.StoreSets(ctx, "g1", sets); err != nil {
		t.Fatal(err)
	}
	return &env{svc: New(ctx, st, p, a, hub), store: st}
}

func ptrTo[T any](v T) *T { return &v }

func (e *env) set(t *testing.T, ident string) startgg.SetFields {
	t.Helper()
	row, err := e.store.GetSet(context.Background(), "g1", ident)
	if err != nil {
		t.Fatal(err)
	}
	var s startgg.SetFields
	_ = json.Unmarshal(row.Data, &s)
	return s
}

func TestAutoModeCallsToTheEventsStations(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	// Station 1 belongs to the other event: e1 gets its own (none) first,
	// then the shared ones, 2 and 3.
	if err := e.svc.SetStationEvent(ctx, "s1", "e2"); err != nil {
		t.Fatal(err)
	}
	if got := e.svc.State().Order["e1"]; len(got) != 2 {
		t.Fatalf("order without auto mode: %v", got)
	}
	if s := e.set(t, "A"); deref(s.State) != startgg.SetStateCreated {
		t.Fatal("called without automatic mode")
	}

	if err := e.svc.SetAuto(ctx, "e1", true, to); err != nil {
		t.Fatal(err)
	}
	for ident, station := range map[string]int{"A": 2, "B": 3} {
		s := e.set(t, ident)
		if deref(s.State) != startgg.SetStateCalled || s.Station == nil || deref(s.Station.Number) != station {
			t.Fatalf("%s: state %d station %+v, want called to %d", ident, deref(s.State), s.Station, station)
		}
	}
	if st := e.svc.State(); st.Auto["e1"] != "TO" || st.Stations["s1"] != "e2" {
		t.Fatalf("state %+v", st)
	}
}

func TestHeldSetIsLeftAlone(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	if err := e.svc.SetAuto(ctx, "e1", true, to); err != nil {
		t.Fatal(err)
	}
	// The TO takes A back to ready: automatic mode must not call it again.
	if _, err := e.svc.actions.Do(ctx, to, actions.Request{Kind: actions.KindUncall, GroupID: "g1", Identifier: "A"}); err != nil {
		t.Fatal(err)
	}
	e.svc.Hold("g1|A")
	e.svc.Step(ctx)
	if s := e.set(t, "A"); deref(s.State) != startgg.SetStateCreated {
		t.Fatalf("held set called again: state %d", deref(s.State))
	}
	e.svc.Release(ctx, "g1|A")
	if s := e.set(t, "A"); deref(s.State) != startgg.SetStateCalled {
		t.Fatalf("released set not called: state %d", deref(s.State))
	}
}

func TestAutoModeWithoutStations(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	// Every station belongs to the other event: e1 has none, so its sets are
	// called without a station, as many as have free players.
	for _, s := range []string{"s1", "s2", "s3"} {
		_ = e.svc.SetStationEvent(ctx, s, "e2")
	}
	_ = e.svc.SetAuto(ctx, "e1", true, to)
	for _, ident := range []string{"A", "B"} {
		s := e.set(t, ident)
		if deref(s.State) != startgg.SetStateCalled || s.Station != nil {
			t.Fatalf("%s: state %d station %+v, want called without station", ident, deref(s.State), s.Station)
		}
	}
	if n := e.svc.State().Notes["e1"]; n != "" {
		t.Fatalf("note %q while sets were called", n)
	}
}
