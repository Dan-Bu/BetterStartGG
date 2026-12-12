// Package schedule decides which set to call next and to which station, and
// in automatic mode calls them by itself.
//
// The order aims at the shortest tournament: sets with the longest chain of
// sets still to follow them (the critical path) go first. In double
// elimination that keeps the losers side moving instead of rushing the
// winners side and then waiting on a long losers bracket. Sets gain priority
// while they wait, so nobody waits forever, and a player is never called
// while still in another set, in any event.
package schedule

import (
	"sort"
	"strings"

	"github.com/Dan-Bu/BetterStartGG/internal/startgg"
)

// agingPerLevel is how long a set has to wait to count one level more.
const agingPerLevel = 10 * 60 // seconds

// Levels returns, per set ID, the length of the longest chain of sets from
// that set to the end of its bracket (the grand final counts 1). Sets are one
// phase group; links come from the slots' prerequisites.
func Levels(sets []*startgg.SetFields) map[string]int {
	next := map[string][]string{} // set → sets its winner or loser goes to
	for _, s := range sets {
		if s == nil || s.Id == nil {
			continue
		}
		for _, sl := range s.Slots {
			if sl != nil && deref(sl.PrereqType) == startgg.PrereqSet && sl.PrereqId != nil {
				next[*sl.PrereqId] = append(next[*sl.PrereqId], string(*s.Id))
			}
		}
	}
	level := map[string]int{}
	visiting := map[string]bool{}
	var walk func(id string) int
	walk = func(id string) int {
		if l, ok := level[id]; ok {
			return l
		}
		if visiting[id] { // a loop would be start.gg's bug; don't hang on it
			return 0
		}
		visiting[id] = true
		best := 0
		for _, n := range next[id] {
			best = max(best, walk(n))
		}
		visiting[id] = false
		level[id] = best + 1
		return best + 1
	}
	for _, s := range sets {
		if s != nil && s.Id != nil {
			walk(string(*s.Id))
		}
	}
	return level
}

// Candidate is a set that could be called now: both players known, waiting.
type Candidate struct {
	Key     string // groupID|identifier
	EventID string
	Level   int
	// ReadyAt is when both players were free (unix seconds).
	ReadyAt int64
	// Players are names, lowercased: the same person across events.
	Players []string
	// Order breaks ties: earlier rounds, winners side, A before B.
	Order int
}

// Station is a setup; EventID "" means shared by all events.
type Station struct {
	ID      string `json:"id"`
	Number  int    `json:"number"`
	EventID string `json:"eventId"`
}

// Assignment is a set to call to a station; a zero Station (no ID) means
// call it without one.
type Assignment struct {
	Key     string
	Station Station
}

// Rank orders candidates, best first: level plus one per agingPerLevel
// waited, then call order.
func Rank(cands []Candidate, now int64) []Candidate {
	out := append([]Candidate(nil), cands...)
	score := func(c Candidate) float64 {
		waited := max(0, now-c.ReadyAt)
		return float64(c.Level) + float64(waited)/agingPerLevel
	}
	sort.SliceStable(out, func(i, j int) bool {
		si, sj := score(out[i]), score(out[j])
		if si != sj {
			return si > sj
		}
		return out[i].Order < out[j].Order
	})
	return out
}

// Plan picks, for the events in auto mode, which ranked candidates go to
// which free stations. A set takes a station of its own event first (lowest
// number), else a shared one. Events in noStations have no stations at all:
// their sets are called without one, as many as have free players. Players in
// busy, or already given a set here, are skipped.
func Plan(ranked []Candidate, free []Station, busy, auto, noStations map[string]bool) []Assignment {
	stations := append([]Station(nil), free...)
	sort.SliceStable(stations, func(i, j int) bool { return stations[i].Number < stations[j].Number })
	taken := map[string]bool{}
	for p := range busy {
		taken[p] = true
	}
	var out []Assignment
	for _, c := range ranked {
		if !auto[c.EventID] || anyTaken(c.Players, taken) {
			continue
		}
		if noStations[c.EventID] {
			out = append(out, Assignment{Key: c.Key})
		} else {
			i := pickStation(stations, c.EventID)
			if i < 0 {
				continue
			}
			out = append(out, Assignment{Key: c.Key, Station: stations[i]})
			stations = append(stations[:i], stations[i+1:]...)
		}
		for _, p := range c.Players {
			taken[p] = true
		}
	}
	return out
}

func pickStation(stations []Station, eventID string) int {
	for i, s := range stations {
		if s.EventID == eventID {
			return i
		}
	}
	for i, s := range stations {
		if s.EventID == "" {
			return i
		}
	}
	return -1
}

func anyTaken(players []string, taken map[string]bool) bool {
	for _, p := range players {
		if taken[p] {
			return true
		}
	}
	return false
}

// PlayerKey identifies a person across events by their tag.
func PlayerKey(name string) string { return strings.ToLower(strings.TrimSpace(name)) }

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}
