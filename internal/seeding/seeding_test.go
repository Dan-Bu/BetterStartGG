package seeding

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/Dan-Bu/BetterStartGG/internal/bracket"
	"github.com/Dan-Bu/BetterStartGG/internal/startgg"
)

func fixture(t *testing.T) (map[string]*startgg.SetFields, []*startgg.SetFields) {
	t.Helper()
	raw, err := os.ReadFile("../../web/src/app/bracket/fixtures/double-elim-6.json")
	if err != nil {
		t.Fatal(err)
	}
	var sets []*startgg.SetFields
	if err := json.Unmarshal(raw, &sets); err != nil {
		t.Fatal(err)
	}
	byIdent := map[string]*startgg.SetFields{}
	for _, s := range sets {
		byIdent[*s.Identifier] = s
	}
	return byIdent, sets
}

func slotNames(s *startgg.SetFields) [2]string {
	var n [2]string
	for i, sl := range s.Slots {
		if i < 2 && sl.Entrant != nil {
			n[i] = *sl.Entrant.Name
		}
	}
	return n
}

func seedOf(s *startgg.SetFields, slot int) (string, int) {
	sd := s.Slots[slot].Seed
	return string(*sd.Id), *sd.SeedNum
}

// Swapping the top seed (who has a first-round bye) with a first-round
// player: the bye now goes to the other player, who advances straight to the
// winners semi-final.
func TestSwapMovesByeAndAdvances(t *testing.T) {
	sets, all := fixture(t)
	fox, foxNum := seedOf(sets["L"], 0) // Fox, bye in L, advances to C
	rat, ratNum := seedOf(sets["A"], 1) // Rat, plays Gryphon in A

	changed := Apply(all, map[string]int{fox: ratNum, rat: foxNum})
	for _, c := range bracket.Progress(all) {
		changed[c] = true
	}

	if got := slotNames(sets["A"]); got != [2]string{"Gryphon", "Fox"} {
		t.Fatalf("A = %v, want Gryphon vs Fox", got)
	}
	if got := slotNames(sets["L"]); got[0] != "Rat" {
		t.Fatalf("L (bye) = %v, want Rat", got)
	}
	if s := sets["L"]; *s.State != startgg.SetStateCompleted || *s.WinnerId != 25484737 {
		t.Fatalf("bye set not settled for Rat: state %v winner %v", *s.State, s.WinnerId)
	}
	if got := slotNames(sets["C"]); got[0] != "Rat" {
		t.Fatalf("C = %v, want Rat from the bye", got)
	}
	if _, n := seedOf(sets["A"], 1); n != ratNum {
		t.Fatalf("slot keeps its seed number: got %d want %d", n, ratNum)
	}
	if prereq := *sets["A"].Slots[1].PrereqId; prereq != fox {
		t.Fatalf("slot prereqId %s, want Fox's seed %s (used for the next drag)", prereq, fox)
	}
	for _, ident := range []string{"A", "L", "C"} {
		if !changed[sets[ident]] {
			t.Errorf("%s not reported as changed", ident)
		}
	}
	if changed[sets["B"]] {
		t.Error("B changed although untouched")
	}
}

// A full reorder (reverse) puts every seed in the slot of its new number.
func TestReorderAll(t *testing.T) {
	sets, all := fixture(t)
	// Collect the 6 seeds by current number.
	byNum := map[int]string{}
	names := map[string]string{}
	for _, s := range all {
		for _, sl := range s.Slots {
			if sl.Seed != nil && sl.Seed.Id != nil && sl.Entrant != nil && *sl.PrereqType == startgg.PrereqSeed {
				byNum[*sl.Seed.SeedNum] = string(*sl.Seed.Id)
				names[string(*sl.Seed.Id)] = *sl.Entrant.Name
			}
		}
	}
	if len(byNum) != 6 {
		t.Fatalf("found %d seeds", len(byNum))
	}
	newNum := map[string]int{}
	for n, id := range byNum {
		newNum[id] = 7 - n
	}
	Apply(all, newNum)
	bracket.Progress(all)
	for _, s := range all {
		for _, sl := range s.Slots {
			if sl.Seed == nil || sl.Seed.Id == nil || *sl.PrereqType != startgg.PrereqSeed {
				continue
			}
			want := names[byNum[7-*sl.Seed.SeedNum]]
			if sl.Entrant == nil || *sl.Entrant.Name != want {
				t.Errorf("set %s slot seed #%d: got %v, want %s", *s.Identifier, *sl.Seed.SeedNum, sl.Entrant, want)
			}
		}
	}
	// The old top seed (bye) now plays round 1; the new top seed has the bye.
	if n := slotNames(sets["L"]); n[0] != names[byNum[6]] {
		t.Fatalf("bye L has %v, want new seed 1 %s", n, names[byNum[6]])
	}
}
