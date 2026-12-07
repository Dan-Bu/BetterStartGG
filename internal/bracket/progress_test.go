package bracket

import (
	"encoding/json"
	"os"
	"sort"
	"testing"

	"github.com/Dan-Bu/BetterStartGG/internal/startgg"
)

// Real completed double elimination brackets from start.gg (player names
// anonymised): 13 and 5 players, both with a played grand final reset.
var realBrackets = []string{"testdata/real-47.json", "testdata/real-23.json"}

func load(t *testing.T, path string) []*startgg.SetFields {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var sets []*startgg.SetFields
	if err := json.Unmarshal(raw, &sets); err != nil {
		t.Fatal(err)
	}
	return sets
}

// blank turns a finished bracket back into its starting point: only the
// seeded first-round slots keep their players, nothing is reported.
func blank(sets []*startgg.SetFields) {
	for _, s := range sets {
		reset(s)
		for _, sl := range s.Slots {
			if deref(sl.PrereqType) != startgg.PrereqSeed {
				sl.Entrant = nil
				sl.Seed = nil
			}
		}
	}
}

func byID(sets []*startgg.SetFields) map[string]*startgg.SetFields {
	m := map[string]*startgg.SetFields{}
	for _, s := range sets {
		m[string(*s.Id)] = s
	}
	return m
}

func players(s *startgg.SetFields) [2]string {
	var p [2]string
	for i, sl := range s.Slots {
		if i < 2 {
			p[i] = entrantID(sl.Entrant)
		}
	}
	return p
}

func hasBye(s *startgg.SetFields) bool {
	for _, sl := range s.Slots {
		if deref(sl.PrereqType) == startgg.PrereqBye {
			return true
		}
	}
	return false
}

// played returns the real sets that were played (not byes) in the order
// they were completed.
func played(truth []*startgg.SetFields) []*startgg.SetFields {
	var out []*startgg.SetFields
	for _, s := range truth {
		if deref(s.State) == startgg.SetStateCompleted && !hasBye(s) {
			out = append(out, s)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return deref(out[i].CompletedAt) < deref(out[j].CompletedAt) })
	return out
}

// report sets a result like a TO would.
func report(s *startgg.SetFields, winner int) {
	s.State = ptr(startgg.SetStateCompleted)
	s.WinnerId = ptr(winner)
}

func assertSame(t *testing.T, sim, truth []*startgg.SetFields) {
	t.Helper()
	want := byID(truth)
	for _, s := range sim {
		w := want[string(*s.Id)]
		if players(s) != players(w) {
			t.Errorf("set %s (%s): players %v, start.gg had %v", deref(s.Identifier), deref(s.FullRoundText), players(s), players(w))
		}
		if deref(s.State) != deref(w.State) || deref(s.WinnerId) != deref(w.WinnerId) {
			t.Errorf("set %s (%s): state %d winner %d, start.gg had %d / %d", deref(s.Identifier), deref(s.FullRoundText),
				deref(s.State), deref(s.WinnerId), deref(w.State), deref(w.WinnerId))
		}
	}
}

// Replaying the real results in order must produce exactly start.gg's
// bracket: every player in the right set, byes done, grand final reset.
func TestReplayRealBrackets(t *testing.T) {
	for _, path := range realBrackets {
		t.Run(path, func(t *testing.T) {
			truth := load(t, path)
			sim := load(t, path)
			blank(sim)
			Progress(sim)
			ids := byID(sim)
			for _, real := range played(truth) {
				s := ids[string(*real.Id)]
				// The players must already be there when the set is played.
				if players(s) != players(real) {
					t.Fatalf("before %s (%s): players %v, want %v", deref(s.Identifier), deref(s.FullRoundText), players(s), players(real))
				}
				report(s, deref(real.WinnerId))
				Progress(sim)
			}
			assertSame(t, sim, truth)
		})
	}
}

// Resetting an early set clears everything that followed from it; reporting
// it again (and replaying the rest) restores the same bracket.
func TestResetCascadesAndRecovers(t *testing.T) {
	truth := load(t, realBrackets[0])
	sim := load(t, realBrackets[0])
	order := played(truth)
	first := byID(sim)[string(*order[0].Id)]

	reset(first)
	changed := Progress(sim)
	if len(changed) == 0 {
		t.Fatal("reset changed nothing downstream")
	}
	// The winner of the reset set must no longer appear in later sets that
	// depended on it.
	for _, s := range sim {
		for _, sl := range s.Slots {
			if deref(sl.PrereqType) == startgg.PrereqSet && deref(sl.PrereqId) == string(*first.Id) && sl.Entrant != nil {
				t.Fatalf("set %s still has %s from the reset set", deref(s.Identifier), entrantID(sl.Entrant))
			}
		}
	}
	// Replaying every played set restores start.gg's final bracket.
	ids := byID(sim)
	for _, real := range order {
		report(ids[string(*real.Id)], deref(real.WinnerId))
		Progress(sim)
	}
	assertSame(t, sim, truth)
}

// If the winners-side player wins the grand final, there is no reset set.
func TestNoGrandFinalResetForWinnersSide(t *testing.T) {
	sets := load(t, "../../web/src/app/bracket/fixtures/double-elim-6.json")
	ids := map[string]*startgg.SetFields{}
	for _, s := range sets {
		ids[deref(s.Identifier)] = s
	}
	gf, gfr := ids["F"], ids["G"]
	gf.Slots[0].Entrant = &startgg.SetFieldsSlotsSetSlotEntrant{Id: idp("1"), Name: ptr("Winners side")}
	gf.Slots[1].Entrant = &startgg.SetFieldsSlotsSetSlotEntrant{Id: idp("2"), Name: ptr("Losers side")}
	// Keep E and K (the grand final's feeders) from overwriting the players.
	gf.Slots[0].PrereqId, gf.Slots[1].PrereqId = ptr("x"), ptr("y")

	report(gf, 1)
	Progress(sets)
	if players(gfr) != [2]string{} {
		t.Fatalf("reset set filled after winners-side win: %v", players(gfr))
	}

	// Feeders known again: the losers-side winner forces the reset.
	gf.Slots[0].PrereqId, gf.Slots[1].PrereqId = ptr(string(*ids["E"].Id)), ptr(string(*ids["K"].Id))
	// E and K are finished without their own feeders: detach those.
	for _, s := range []*startgg.SetFields{ids["E"], ids["K"]} {
		for _, sl := range s.Slots {
			sl.PrereqId = ptr("elsewhere")
		}
	}
	ids["E"].State, ids["E"].WinnerId = ptr(startgg.SetStateCompleted), ptr(1)
	ids["E"].Slots[0].Entrant = gf.Slots[0].Entrant
	ids["K"].State, ids["K"].WinnerId = ptr(startgg.SetStateCompleted), ptr(2)
	ids["K"].Slots[0].Entrant = gf.Slots[1].Entrant
	report(gf, 2)
	Progress(sets)
	if players(gfr) != [2]string{"2", "1"} {
		t.Fatalf("reset set after losers-side win: %v", players(gfr))
	}
}

// Running on start.gg's own consistent data changes nothing.
func TestIdempotentOnRealData(t *testing.T) {
	for _, path := range realBrackets {
		sets := load(t, path)
		if ch := Progress(sets); len(ch) != 0 {
			t.Errorf("%s: changed %d sets of start.gg's own final bracket, e.g. %s", path, len(ch), deref(ch[0].Identifier))
		}
	}
}

func idp(s string) *startgg.ID { id := startgg.ID(s); return &id }
