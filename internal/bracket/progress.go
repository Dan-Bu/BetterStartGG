// Package bracket advances players through an elimination bracket locally,
// the way start.gg does, so the event keeps running while start.gg is
// unreachable: a reported set immediately fills the next sets, bye sets
// complete themselves, and a reset clears everything that depended on it.
//
// It works only from what start.gg tells us about each slot (prereqType,
// prereqId, prereqPlacement); it never invents bracket structure. start.gg's
// own answer replaces the local guess as soon as it arrives.
package bracket

import (
	"github.com/Dan-Bu/BetterStartGG/internal/startgg"
)

// Slot prerequisite placements.
const (
	placementWinner = 1
	placementLoser  = 2
)

// Progress brings every set in line with the results of the sets it depends
// on and returns the sets it changed (modified in place). Sets of one phase
// group must be passed together; prerequisites outside the list are ignored.
func Progress(sets []*startgg.SetFields) []*startgg.SetFields {
	byID := make(map[string]*startgg.SetFields, len(sets))
	for _, s := range sets {
		if s != nil && s.Id != nil {
			byID[string(*s.Id)] = s
		}
	}
	changed := map[*startgg.SetFields]bool{}
	// Each pass settles at least one more level of the bracket.
	for pass := 0; pass <= len(sets); pass++ {
		dirty := false
		for _, s := range sets {
			if s == nil {
				continue
			}
			if fillSlots(s, byID) {
				changed[s] = true
				dirty = true
			}
			if settleBye(s) {
				changed[s] = true
				dirty = true
			}
		}
		if !dirty {
			break
		}
	}
	var out []*startgg.SetFields
	for _, s := range sets {
		if changed[s] {
			out = append(out, s)
		}
	}
	return out
}

// fillSlots puts the winner/loser of each prerequisite set into s. If an
// occupant changes (a prerequisite was reset or re-reported), s itself goes
// back to not started: its result is no longer valid.
func fillSlots(s *startgg.SetFields, byID map[string]*startgg.SetFields) bool {
	changed := false
	for _, sl := range s.Slots {
		if sl == nil || deref(sl.PrereqType) != startgg.PrereqSet || sl.PrereqId == nil {
			continue
		}
		src := byID[*sl.PrereqId]
		if src == nil {
			continue // other group or unknown: leave as start.gg said
		}
		want, seed := advancing(src, deref(sl.PrereqPlacement))
		if isGrandFinalReset(s, src) && !resetNeeded(src, byID) {
			want, seed = nil, nil
		}
		if entrantID(sl.Entrant) == entrantID(want) {
			continue
		}
		if sl.Entrant != nil && progressed(s) {
			reset(s)
		}
		sl.Entrant = copyEntrant(want)
		sl.Seed = copySeed(seed)
		sl.Standing = nil
		changed = true
	}
	return changed
}

// settleBye completes a set that has one player and a bye (start.gg does the
// same), and undoes that when the player is taken away again.
func settleBye(s *startgg.SetFields) bool {
	hasBye := false
	var players []*startgg.SetFieldsSlotsSetSlotEntrant
	for _, sl := range s.Slots {
		if sl == nil {
			continue
		}
		if deref(sl.PrereqType) == startgg.PrereqBye {
			hasBye = true
		} else if sl.Entrant != nil {
			players = append(players, sl.Entrant)
		}
	}
	if !hasBye {
		return false
	}
	state := deref(s.State)
	switch {
	case len(players) == 1 && state != startgg.SetStateCompleted:
		s.State = ptr(startgg.SetStateCompleted)
		w, _ := players[0].Id.Int()
		s.WinnerId = ptr(int(w))
		return true
	case len(players) == 0 && state == startgg.SetStateCompleted:
		reset(s)
		return true
	}
	return false
}

// advancing returns the entrant (and seed) that leaves src at placement.
func advancing(src *startgg.SetFields, placement int) (*startgg.SetFieldsSlotsSetSlotEntrant, *startgg.SetFieldsSlotsSetSlotSeed) {
	if deref(src.State) != startgg.SetStateCompleted || src.WinnerId == nil {
		return nil, nil
	}
	winner := *src.WinnerId
	for _, sl := range src.Slots {
		if sl == nil || sl.Entrant == nil || sl.Entrant.Id == nil {
			continue
		}
		id, ok := sl.Entrant.Id.Int()
		if !ok {
			continue
		}
		isWinner := int(id) == winner
		if (placement == placementWinner && isWinner) || (placement == placementLoser && !isWinner) {
			return sl.Entrant, sl.Seed
		}
	}
	return nil, nil
}

// isGrandFinalReset: both of s's slots come from the same set (its winner
// and its loser) — only the grand final reset is built like that.
func isGrandFinalReset(s, src *startgg.SetFields) bool {
	n := 0
	for _, sl := range s.Slots {
		if sl != nil && deref(sl.PrereqType) == startgg.PrereqSet && sl.PrereqId != nil && src.Id != nil && *sl.PrereqId == string(*src.Id) {
			n++
		}
	}
	return n == 2
}

// resetNeeded: the grand final was won by the player from the losers side.
// If the winners-side player wins, there is no reset.
func resetNeeded(gf *startgg.SetFields, byID map[string]*startgg.SetFields) bool {
	winner, _ := advancing(gf, placementWinner)
	if winner == nil {
		return false
	}
	for _, sl := range gf.Slots {
		if sl == nil || sl.PrereqId == nil || entrantID(sl.Entrant) != entrantID(winner) {
			continue
		}
		if from := byID[*sl.PrereqId]; from != nil && deref(from.Round) < 0 {
			return true // came from the losers bracket
		}
		return false
	}
	return true // unknown structure: show the reset rather than hide it
}

// progressed: the set was called, started or has a result.
func progressed(s *startgg.SetFields) bool {
	st := deref(s.State)
	return st == startgg.SetStateCalled || st == startgg.SetStateInProgress || st == startgg.SetStateCompleted
}

// reset returns a set to "not started", as resetSet does.
func reset(s *startgg.SetFields) {
	s.State = ptr(startgg.SetStateCreated)
	s.WinnerId = nil
	s.DisplayScore = nil
	s.StartedAt = nil
	s.CompletedAt = nil
	for _, sl := range s.Slots {
		if sl != nil {
			sl.Standing = nil
		}
	}
}

func entrantID(e *startgg.SetFieldsSlotsSetSlotEntrant) string {
	if e == nil || e.Id == nil {
		return ""
	}
	return string(*e.Id)
}

func copyEntrant(e *startgg.SetFieldsSlotsSetSlotEntrant) *startgg.SetFieldsSlotsSetSlotEntrant {
	if e == nil {
		return nil
	}
	c := *e
	return &c
}

func copySeed(s *startgg.SetFieldsSlotsSetSlotSeed) *startgg.SetFieldsSlotsSetSlotSeed {
	if s == nil {
		return nil
	}
	c := *s
	return &c
}

func ptr[T any](v T) *T { return &v }

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}
