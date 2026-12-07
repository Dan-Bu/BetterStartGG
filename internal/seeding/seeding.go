// Package seeding reads and changes the seeding of a phase before it starts:
// as a whole new order (seeding list) or by swapping two seeds (dragging a
// player onto another first-round slot in the bracket).
//
// Seeding needs start.gg to be reachable; it is not queued like results.
// start.gg applies changes immediately but its set reads lag behind, so the
// new order is also applied to the stored bracket preview right away and
// polling of the affected groups pauses briefly.
package seeding

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Dan-Bu/BetterStartGG/internal/bracket"
	"github.com/Dan-Bu/BetterStartGG/internal/startgg"
	"github.com/Dan-Bu/BetterStartGG/internal/store"
	"github.com/Dan-Bu/BetterStartGG/internal/syncer"
)

// HoldFor is how long polled sets of a reseeded group are ignored.
const HoldFor = 75 * time.Second

// ErrStarted: start.gg refuses seed changes once a phase has started.
var ErrStarted = errors.New("this phase has already started; seeding can no longer change")

// Seed is one entry of a phase's seeding.
type Seed struct {
	ID           string `json:"id"`
	SeedNum      int    `json:"seedNum"`
	GroupSeedNum int    `json:"groupSeedNum"`
	GroupID      string `json:"groupId"`
	EntrantID    string `json:"entrantId"`
	Name         string `json:"name"`
}

// PhaseSeeds is a phase's seeding in seed order.
type PhaseSeeds struct {
	PhaseID  string `json:"phaseId"`
	Editable bool   `json:"editable"`
	Seeds    []Seed `json:"seeds"`
}

// Service changes seeding on start.gg.
type Service struct {
	store  *store.Store
	poller *syncer.Poller
}

// New creates the service.
func New(st *store.Store, p *syncer.Poller) *Service {
	return &Service{store: st, poller: p}
}

// Seeds loads a phase's seeding from start.gg.
func (s *Service) Seeds(ctx context.Context, c *startgg.Client, phaseID string) (PhaseSeeds, error) {
	ctx = startgg.WithPriority(ctx, startgg.PriorityInteractive)
	out := PhaseSeeds{PhaseID: phaseID, Seeds: []Seed{}}
	var state startgg.ActivityState
	nodes, err := startgg.All(ctx, func(ctx context.Context, page int) ([]*startgg.PhaseSeedsPhaseSeedsSeedConnectionNodesSeed, startgg.PageInfo, error) {
		resp, err := startgg.PhaseSeeds(ctx, c, startgg.ID(phaseID), page, startgg.PerPage(4, 3))
		if err != nil || resp.Phase == nil || resp.Phase.Seeds == nil {
			return nil, startgg.PageInfo{}, err
		}
		state = deref(resp.Phase.State)
		info := startgg.PageInfo{}
		if pi := resp.Phase.Seeds.PageInfo; pi != nil {
			info.Total, info.TotalPages = deref(pi.Total), deref(pi.TotalPages)
		}
		return resp.Phase.Seeds.Nodes, info, nil
	})
	if err != nil {
		return out, err
	}
	out.Editable = state == "" || state == startgg.ActivityStateCreated
	for _, n := range nodes {
		if n == nil || n.Id == nil || deref(n.IsBye) {
			continue
		}
		sd := Seed{ID: string(*n.Id), SeedNum: deref(n.SeedNum), GroupSeedNum: deref(n.GroupSeedNum)}
		if n.PhaseGroup != nil && n.PhaseGroup.Id != nil {
			sd.GroupID = string(*n.PhaseGroup.Id)
		}
		if n.Entrant != nil {
			sd.EntrantID = string(deref(n.Entrant.Id))
			sd.Name = deref(n.Entrant.Name)
		}
		out.Seeds = append(out.Seeds, sd)
	}
	sort.Slice(out.Seeds, func(i, j int) bool { return out.Seeds[i].SeedNum < out.Seeds[j].SeedNum })
	return out, nil
}

// Reorder gives the seeds the order of seedIDs (first = seed 1). Every seed
// of the phase must be listed.
func (s *Service) Reorder(ctx context.Context, c *startgg.Client, phaseID string, seedIDs []string) error {
	if len(seedIDs) == 0 {
		return errors.New("empty seeding")
	}
	seen := map[string]bool{}
	mapping := make([]*startgg.UpdatePhaseSeedInfo, len(seedIDs))
	newNum := map[string]int{}
	for i, id := range seedIDs {
		if seen[id] {
			return fmt.Errorf("seed %s listed twice", id)
		}
		seen[id] = true
		mapping[i] = &startgg.UpdatePhaseSeedInfo{SeedId: startgg.ID(id), SeedNum: startgg.ID(strconv.Itoa(i + 1))}
		newNum[id] = i + 1
	}
	strict := true
	ctx = startgg.WithPriority(ctx, startgg.PriorityMutation)
	if _, err := startgg.UpdatePhaseSeeding(ctx, c, startgg.ID(phaseID), mapping, &strict); err != nil {
		return explain(err)
	}
	return s.applyLocally(ctx, phaseID, newNum)
}

// Swap exchanges the places of two seeds.
func (s *Service) Swap(ctx context.Context, c *startgg.Client, phaseID, seed1, seed2 string) error {
	ctx = startgg.WithPriority(ctx, startgg.PriorityMutation)
	resp, err := startgg.SwapSeeds(ctx, c, startgg.ID(phaseID), startgg.ID(seed1), startgg.ID(seed2))
	if err != nil {
		return explain(err)
	}
	newNum := map[string]int{}
	for _, sd := range resp.SwapSeeds {
		if sd != nil && sd.Id != nil && sd.SeedNum != nil {
			newNum[string(*sd.Id)] = *sd.SeedNum
		}
	}
	return s.applyLocally(ctx, phaseID, newNum)
}

// applyLocally updates the stored bracket preview of the phase's groups:
// a first-round slot belongs to a seed number, so it gets the seed that now
// has that number.
func (s *Service) applyLocally(ctx context.Context, phaseID string, newNum map[string]int) error {
	for _, groupID := range s.groupsOf(phaseID) {
		rows, err := s.store.GroupSets(ctx, groupID)
		if err != nil {
			return err
		}
		sets := make([]*startgg.SetFields, len(rows))
		for i, r := range rows {
			var set startgg.SetFields
			if err := json.Unmarshal(r.Data, &set); err != nil {
				return err
			}
			sets[i] = &set
		}
		changed := Apply(sets, newNum)
		for _, c := range bracket.Progress(sets) {
			changed[c] = true
		}
		var out []store.SetRow
		for i, set := range sets {
			if !changed[set] {
				continue
			}
			data, err := json.Marshal(set)
			if err != nil {
				return err
			}
			r := rows[i]
			r.Data, r.State = data, deref(set.State)
			if err := s.store.PutSet(ctx, r); err != nil {
				return err
			}
			out = append(out, r)
		}
		s.poller.Hold(groupID, HoldFor)
		s.poller.PublishSets(out)
	}
	return nil
}

// Apply moves seeds to the first-round slots of their new seed numbers.
// newNum holds the changed seeds (seed ID → new seed number). Bye sets that
// get a different player are reopened so bracket.Progress settles them
// again. Returns the sets it changed.
func Apply(sets []*startgg.SetFields, newNum map[string]int) map[*startgg.SetFields]bool {
	// Who sits in which slot now, by seed ID.
	type occupant struct {
		seed    startgg.SetFieldsSlotsSetSlotSeed
		entrant *startgg.SetFieldsSlotsSetSlotEntrant
	}
	bySeed := map[string]occupant{}
	byNum := map[int]string{} // current seed number → seed ID
	for _, set := range sets {
		for _, sl := range set.Slots {
			if sl == nil || deref(sl.PrereqType) != startgg.PrereqSeed || sl.Seed == nil || sl.Seed.Id == nil {
				continue
			}
			id := string(*sl.Seed.Id)
			bySeed[id] = occupant{seed: *sl.Seed, entrant: sl.Entrant}
			byNum[deref(sl.Seed.SeedNum)] = id
		}
	}
	// Seed number → seed ID after the change.
	target := map[int]string{}
	for num, id := range byNum {
		if n, ok := newNum[id]; ok {
			target[n] = id
		} else if _, taken := target[num]; !taken {
			target[num] = id
		}
	}
	changed := map[*startgg.SetFields]bool{}
	for _, set := range sets {
		for _, sl := range set.Slots {
			if sl == nil || deref(sl.PrereqType) != startgg.PrereqSeed || sl.Seed == nil {
				continue
			}
			num := deref(sl.Seed.SeedNum)
			id, ok := target[num]
			if !ok || sl.Seed.Id == nil || id == string(*sl.Seed.Id) {
				continue
			}
			occ := bySeed[id]
			seed := occ.seed
			seed.SeedNum = ptr(num)
			sl.Seed = &seed
			sl.PrereqId = ptr(id)
			sl.Entrant = occ.entrant
			sl.Standing = nil
			if deref(set.State) == startgg.SetStateCompleted { // bye set: settle again
				set.State = ptr(startgg.SetStateCreated)
				set.WinnerId = nil
			}
			changed[set] = true
		}
	}
	return changed
}

func (s *Service) groupsOf(phaseID string) []string {
	ov := s.poller.Snapshot().Overview
	if ov == nil {
		return nil
	}
	for _, e := range ov.Events {
		if e == nil {
			continue
		}
		for _, ph := range e.Phases {
			if ph == nil || ph.Id == nil || string(*ph.Id) != phaseID || ph.PhaseGroups == nil {
				continue
			}
			var out []string
			for _, g := range ph.PhaseGroups.Nodes {
				if g != nil && g.Id != nil {
					out = append(out, string(*g.Id))
				}
			}
			return out
		}
	}
	return nil
}

// explain turns start.gg's refusal for started phases into ErrStarted.
func explain(err error) error {
	var e *startgg.Error
	if errors.As(err, &e) && e.Kind == startgg.KindGraphQL && strings.Contains(strings.ToLower(e.Message), "started phase") {
		return ErrStarted
	}
	return err
}

func ptr[T any](v T) *T { return &v }

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}
