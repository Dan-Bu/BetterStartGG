package actions

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/Dan-Bu/BetterStartGG/internal/startgg"
)

// Station is a setup the opening sets can be called to.
type Station struct {
	ID     string
	Number int
}

// StartGroup starts a bracket (phase group): start.gg has no "start"
// mutation, but calling a set of an unstarted group starts it. The sets that
// can be played right away are called, one per free station; without any
// stations, all of them. The rest stay "ready to call" on the TO dashboard.
// Like every action it is applied here at once and sent when online.
func (s *Service) StartGroup(ctx context.Context, actor Actor, groupID string) (int, error) {
	rows, err := s.store.GroupSets(ctx, groupID)
	if err != nil {
		return 0, err
	}
	if len(rows) == 0 {
		return 0, fmt.Errorf("%w: no sets in this bracket (yet)", ErrInvalid)
	}
	sets := make([]*startgg.SetFields, 0, len(rows))
	for _, r := range rows {
		var set startgg.SetFields
		if err := json.Unmarshal(r.Data, &set); err != nil {
			return 0, err
		}
		sets = append(sets, &set)
	}
	if started(sets) {
		return 0, fmt.Errorf("%w: this bracket has already started", ErrInvalid)
	}
	// Round robin: every set has both players from the start, so later
	// rounds are playable too; never call one player into two sets at once.
	opening := onePerPlayer(playable(sets))
	if len(opening) == 0 {
		return 0, fmt.Errorf("%w: no set has both players yet; check the seeding", ErrInvalid)
	}

	all := s.stations()
	if s.stationsFor != nil {
		all = s.stationsFor(groupID, all)
	}
	free := s.freeStations(ctx, all)
	n := len(opening)
	if len(all) > 0 {
		// One set per free station, but at least one: the first call is
		// what starts the bracket on start.gg.
		n = max(1, min(n, len(free)))
	}
	for i, set := range opening[:n] {
		ident := deref(set.Identifier)
		if _, err := s.Do(ctx, actor, Request{Kind: KindCall, GroupID: groupID, Identifier: ident}); err != nil {
			return i, err
		}
		if i < len(free) {
			st := free[i]
			req := Request{Kind: KindStation, GroupID: groupID, Identifier: ident,
				Station: &StationPayload{StationID: st.ID, Number: st.Number}}
			if _, err := s.Do(ctx, actor, req); err != nil {
				return i + 1, err
			}
		}
	}
	return n, nil
}

// started: start.gg created the real sets, or something was already called,
// played or reported.
func started(sets []*startgg.SetFields) bool {
	for _, set := range sets {
		if set.Id != nil && !set.Id.IsPreview() {
			return true
		}
		if deref(set.State) != startgg.SetStateCreated {
			return true
		}
	}
	return false
}

// playable returns the sets with both players known, in calling order:
// earliest rounds first, winners side before losers side, then A, B, … AA.
func playable(sets []*startgg.SetFields) []*startgg.SetFields {
	var out []*startgg.SetFields
	for _, set := range sets {
		if deref(set.State) == startgg.SetStateCreated && len(entrantIDs(set)) == 2 {
			out = append(out, set)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		ri, rj := deref(out[i].Round), deref(out[j].Round)
		if abs(ri) != abs(rj) {
			return abs(ri) < abs(rj)
		}
		if ri != rj {
			return ri > rj
		}
		ii, ij := deref(out[i].Identifier), deref(out[j].Identifier)
		if len(ii) != len(ij) {
			return len(ii) < len(ij)
		}
		return ii < ij
	})
	return out
}

// onePerPlayer keeps, in order, only sets whose players are not already in
// an earlier kept set.
func onePerPlayer(sets []*startgg.SetFields) []*startgg.SetFields {
	used := map[string]bool{}
	var out []*startgg.SetFields
next:
	for _, set := range sets {
		ids := entrantIDs(set)
		for _, id := range ids {
			if used[id] {
				continue next
			}
		}
		for _, id := range ids {
			used[id] = true
		}
		out = append(out, set)
	}
	return out
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// SetStationFilter decides which stations a group's sets are called to.
func (s *Service) SetStationFilter(f func(groupID string, all []Station) []Station) {
	s.stationsFor = f
}

// stations of the configured tournament, by number.
func (s *Service) stations() []Station {
	ov := s.poller.Snapshot().Overview
	if ov == nil || ov.Stations == nil {
		return nil
	}
	var out []Station
	for _, n := range ov.Stations.Nodes {
		if n != nil && n.Id != nil {
			out = append(out, Station{ID: string(*n.Id), Number: deref(n.Number)})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Number < out[j].Number })
	return out
}

// freeStations leaves out stations with a called or running set in any
// bracket of the selected events.
func (s *Service) freeStations(ctx context.Context, all []Station) []Station {
	busy := map[string]bool{}
	for _, g := range s.poller.WatchedGroups() {
		rows, err := s.store.GroupSets(ctx, g)
		if err != nil {
			continue
		}
		for _, r := range rows {
			if r.State != startgg.SetStateCalled && r.State != startgg.SetStateInProgress {
				continue
			}
			var set startgg.SetFields
			if json.Unmarshal(r.Data, &set) == nil && set.Station != nil && set.Station.Id != nil {
				busy[string(*set.Station.Id)] = true
			}
		}
	}
	var out []Station
	for _, st := range all {
		if !busy[st.ID] {
			out = append(out, st)
		}
	}
	return out
}
