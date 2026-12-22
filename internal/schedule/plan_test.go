package schedule

import (
	"strings"
	"testing"

	"github.com/Dan-Bu/BetterStartGG/internal/startgg"
)

// set builds a set whose slots come from earlier sets: from[i] = "A:1"
// means the winner of A, "A:2" its loser.
func set(id string, round int, from ...string) *startgg.SetFields {
	sid := startgg.ID(id)
	s := &startgg.SetFields{Id: &sid, Identifier: &id, Round: &round}
	for _, f := range from {
		src, place := f[:len(f)-2], int(f[len(f)-1]-'0')
		typ := startgg.PrereqSet
		s.Slots = append(s.Slots, &startgg.SetFieldsSlotsSetSlot{PrereqType: &typ, PrereqId: &src, PrereqPlacement: &place})
	}
	return s
}

// Four-player double elimination with grand final reset.
func doubleElim() []*startgg.SetFields {
	return []*startgg.SetFields{
		set("A", 1), set("B", 1), // winners round 1
		set("C", 2, "A:1", "B:1"),  // winners final
		set("D", -1, "A:2", "B:2"), // losers round 1
		set("E", -2, "C:2", "D:1"), // losers final
		set("F", 3, "C:1", "E:1"),  // grand final
		set("G", 4, "F:1", "F:2"),  // reset
	}
}

func TestLevelsFollowTheLongestChain(t *testing.T) {
	got := Levels(doubleElim())
	want := map[string]int{"G": 1, "F": 2, "E": 3, "C": 4, "D": 4, "A": 5, "B": 5}
	for id, l := range want {
		if got[id] != l {
			t.Errorf("level %s = %d, want %d", id, got[id], l)
		}
	}
}

func TestLosersSideIsNotLeftBehind(t *testing.T) {
	// Winners final (C) and losers round 1 (D) are both ready: same chain
	// length, so the earlier round (the losers side) goes first.
	sets := doubleElim()
	l := Levels(sets)
	cands := []Candidate{
		{Key: "C", Level: l["C"], Order: callOrder(sets[2])},
		{Key: "D", Level: l["D"], Order: callOrder(sets[3])},
	}
	if r := Rank(cands, 0); r[0].Key != "D" {
		t.Fatalf("first = %s, want the losers set D", r[0].Key)
	}
}

func TestWaitingRaisesPriority(t *testing.T) {
	now := int64(10_000)
	cands := []Candidate{
		{Key: "fresh", Level: 5, ReadyAt: now},
		{Key: "waited", Level: 3, ReadyAt: now - 25*60}, // 2.5 levels for 25 minutes
	}
	if r := Rank(cands, now); r[0].Key != "waited" {
		t.Fatalf("first = %s, want the set that waited", r[0].Key)
	}
}

func TestPlanStationsAndPlayers(t *testing.T) {
	ranked := []Candidate{
		{Key: "t8-1", EventID: "t8", Players: []string{"wolf", "fox"}},
		{Key: "t8-2", EventID: "t8", Players: []string{"fox", "rat"}}, // fox is taken by t8-1
		{Key: "t8-3", EventID: "t8", Players: []string{"cat", "dog"}},
		{Key: "sf-1", EventID: "sf", Players: []string{"wolf", "owl"}}, // wolf too, across events
		{Key: "sf-2", EventID: "sf", Players: []string{"emu", "yak"}},
		{Key: "sf-3", EventID: "sf", Players: []string{"bee", "ant"}},
		{Key: "rv-1", EventID: "rv", Players: []string{"elk", "gnu"}}, // not in auto mode
	}
	free := []Station{
		{ID: "s3", Number: 3, EventID: "sf"},
		{ID: "s1", Number: 1, EventID: "t8"},
		{ID: "s9", Number: 9},
	}
	busy := map[string]bool{"cat": true}
	got := Plan(ranked, free, busy, map[string]bool{"t8": true, "sf": true}, nil)
	want := []string{"t8-1 → station 1", "sf-2 → station 3", "sf-3 → station 9"}
	if len(got) != len(want) {
		t.Fatalf("plan = %v, want %v", got, want)
	}
	for i := range want {
		if got[i].String() != want[i] {
			t.Errorf("plan[%d] = %s, want %s", i, got[i], want[i])
		}
	}
}

func TestCallOrder(t *testing.T) {
	a := set("B", 1)
	b := set("AA", 1)
	c := set("C", -1)
	d := set("A", 2)
	if !(callOrder(a) < callOrder(b) && callOrder(b) < callOrder(c) && callOrder(c) < callOrder(d)) {
		t.Fatalf("order: %d %d %d %d", callOrder(a), callOrder(b), callOrder(c), callOrder(d))
	}
}

func TestNamesSplitDoublesTeams(t *testing.T) {
	ent := func(id, name string) *startgg.SetFieldsSlotsSetSlot {
		i := startgg.ID(id)
		return &startgg.SetFieldsSlotsSetSlot{Entrant: &startgg.SetFieldsSlotsSetSlotEntrant{Id: &i, Name: &name}}
	}
	set := &startgg.SetFields{Slots: []*startgg.SetFieldsSlotsSetSlot{ent("1", "mike / Pippo"), ent("2", "Wolf / Fox")}}
	if got := strings.Join(names(set, nil), ","); got != "mike,pippo,wolf,fox" {
		t.Fatalf("without roster: %s", got)
	}
	usersOf := func(id string) []string {
		if id == "1" {
			return []string{"10", "11"}
		}
		return nil
	}
	if got := strings.Join(names(set, usersOf), ","); got != "user:10,user:11,wolf,fox" {
		t.Fatalf("with roster: %s", got)
	}
	// Someone busy in singles blocks their doubles set.
	busy := map[string]bool{PlayerKey("Fox"): true}
	ranked := []Candidate{{Key: "d|A", EventID: "dbl", Players: names(set, nil)}}
	if got := Plan(ranked, nil, busy, map[string]bool{"dbl": true}, map[string]bool{"dbl": true}); len(got) != 0 {
		t.Fatalf("doubles set called while Fox plays singles: %v", got)
	}
}
