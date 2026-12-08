package actions

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/Dan-Bu/BetterStartGG/internal/startgg"
)

// previewGroup stores the fixture bracket as an unstarted group "g3".
func previewGroup(t *testing.T, e *env) {
	t.Helper()
	raw, _ := os.ReadFile(fixture)
	var plain []map[string]any
	_ = json.Unmarshal(raw, &plain)
	for _, x := range plain {
		x["id"] = "preview_7_" + x["identifier"].(string)
		x["state"] = float64(startgg.SetStateCreated)
		x["winnerId"] = nil
	}
	b, _ := json.Marshal(plain)
	var sets []*startgg.SetFields
	_ = json.Unmarshal(b, &sets)
	if err := e.poll.StoreSets(context.Background(), "g3", sets); err != nil {
		t.Fatal(err)
	}
}

func TestPlayableOrder(t *testing.T) {
	r := func(round int, ident string) *startgg.SetFields {
		a, b := startgg.ID("1"), startgg.ID("2")
		return &startgg.SetFields{Round: &round, Identifier: &ident, State: ptr(startgg.SetStateCreated),
			Slots: []*startgg.SetFieldsSlotsSetSlot{{Entrant: &startgg.SetFieldsSlotsSetSlotEntrant{Id: &a}}, {Entrant: &startgg.SetFieldsSlotsSetSlotEntrant{Id: &b}}}}
	}
	got := playable([]*startgg.SetFields{r(-1, "N"), r(2, "C"), r(1, "AA"), r(1, "B"), r(1, "A")})
	var ids []string
	for _, s := range got {
		ids = append(ids, *s.Identifier)
	}
	if strings.Join(ids, ",") != "A,B,AA,N,C" {
		t.Fatalf("order %v", ids)
	}
}

// Round robin: all sets are playable at once; a player is called once.
func TestOnePerPlayer(t *testing.T) {
	r := func(ident, p1, p2 string) *startgg.SetFields {
		a, b := startgg.ID(p1), startgg.ID(p2)
		return &startgg.SetFields{Identifier: &ident,
			Slots: []*startgg.SetFieldsSlotsSetSlot{{Entrant: &startgg.SetFieldsSlotsSetSlotEntrant{Id: &a}}, {Entrant: &startgg.SetFieldsSlotsSetSlotEntrant{Id: &b}}}}
	}
	// 4-player pool: round 1 is 1-4, 2-3; round 2 is 1-3, 4-2.
	got := onePerPlayer([]*startgg.SetFields{r("A", "1", "4"), r("B", "2", "3"), r("C", "1", "3"), r("D", "4", "2")})
	var ids []string
	for _, s := range got {
		ids = append(ids, *s.Identifier)
	}
	if strings.Join(ids, ",") != "A,B" {
		t.Fatalf("called %v", ids)
	}
}

func TestStartGroupCallsOpeningSets(t *testing.T) {
	e := setup(t)
	previewGroup(t, e)
	ctx := context.Background()
	n, err := e.svc.StartGroup(ctx, to, "g3")
	if err != nil || n != 2 { // A and B are the only sets with both players
		t.Fatalf("called %d, %v", n, err)
	}
	for _, id := range []string{"A", "B"} {
		row, _ := e.store.GetSet(ctx, "g3", id)
		if row.State != startgg.SetStateCalled {
			t.Fatalf("%s state %d", id, row.State)
		}
	}
	if _, err := e.svc.StartGroup(ctx, to, "g3"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("second start: %v", err)
	}
}
