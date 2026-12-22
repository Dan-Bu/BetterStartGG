package schedule

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Dan-Bu/BetterStartGG/internal/actions"
	"github.com/Dan-Bu/BetterStartGG/internal/live"
	"github.com/Dan-Bu/BetterStartGG/internal/startgg"
	"github.com/Dan-Bu/BetterStartGG/internal/store"
	"github.com/Dan-Bu/BetterStartGG/internal/syncer"
)

const settingKey = "schedule"

// config is what the TO set; kept in the database.
type config struct {
	// Auto: events in automatic mode, with the TO whose login sends the calls.
	Auto map[string]autoBy `json:"auto"`
	// Stations: station ID → event it belongs to. Missing: shared.
	Stations map[string]string `json:"stations"`
}

type autoBy struct {
	Session string `json:"session"`
	Name    string `json:"name"`
}

// State is what TO screens show; broadcast as the "schedule" event.
type State struct {
	// Auto: event ID → name of the TO who switched automatic mode on.
	Auto map[string]string `json:"auto"`
	// Stations: station ID → event ID, for stations that belong to one event.
	Stations map[string]string `json:"stations"`
	// Order: event ID → its ready sets (groupID|identifier), best first.
	Order map[string][]string `json:"order"`
	// Held: sets the TO moved back to ready; automatic mode leaves them alone.
	Held []string `json:"held"`
	// Notes: event ID → why automatic mode calls nothing right now.
	Notes map[string]string `json:"notes"`
}

// Service keeps the order of ready sets current and, for events in
// automatic mode, calls the best ones to free stations.
type Service struct {
	store   *store.Store
	poller  *syncer.Poller
	actions *actions.Service
	hub     *live.Hub
	now     func() int64

	mu    sync.Mutex
	cfg   config
	held  map[string]bool
	state State
	last  []byte // last published state
	run   sync.Mutex
}

// New loads the TO's settings.
func New(ctx context.Context, st *store.Store, p *syncer.Poller, a *actions.Service, hub *live.Hub) *Service {
	s := &Service{store: st, poller: p, actions: a, hub: hub, held: map[string]bool{},
		now: func() int64 { return time.Now().Unix() }}
	_ = st.JSONSetting(ctx, settingKey, &s.cfg)
	if s.cfg.Auto == nil {
		s.cfg.Auto = map[string]autoBy{}
	}
	if s.cfg.Stations == nil {
		s.cfg.Stations = map[string]string{}
	}
	s.state = s.baseStateLocked()
	a.SetStationFilter(s.stationsFor)
	return s
}

// stationsFor keeps the stations a group's event may use, its own first.
func (s *Service) stationsFor(groupID string, all []actions.Station) []actions.Station {
	snap := s.poller.Snapshot()
	event := groupEvents(snap)[groupID]
	selected := map[string]bool{}
	for _, id := range snap.Config.EventIDs {
		selected[id] = true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var own, shared []actions.Station
	for _, st := range all {
		switch ev := s.cfg.Stations[st.ID]; {
		case ev == event:
			own = append(own, st)
		case ev == "" || !selected[ev]:
			shared = append(shared, st)
		}
	}
	return append(own, shared...)
}

// State returns what TO screens show.
func (s *Service) State() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

// SetAuto switches automatic mode for an event. Calls are sent with the
// login of the TO who switched it on.
func (s *Service) SetAuto(ctx context.Context, eventID string, on bool, by actions.Actor) error {
	s.mu.Lock()
	if on {
		s.cfg.Auto[eventID] = autoBy{Session: by.Session, Name: by.Name}
	} else {
		delete(s.cfg.Auto, eventID)
	}
	// A fresh start: sets held back earlier may be called again.
	for k := range s.held {
		if s.eventOfKey(k) == eventID {
			delete(s.held, k)
		}
	}
	err := s.saveLocked(ctx)
	s.mu.Unlock()
	if err == nil {
		_ = s.store.Audit(ctx, by.Name, by.Device, "auto-mode", map[string]any{"eventId": eventID, "on": on})
		s.Step(ctx)
	}
	return err
}

// SetStationEvent gives a station to one event ("": shared by all).
func (s *Service) SetStationEvent(ctx context.Context, stationID, eventID string) error {
	s.mu.Lock()
	if eventID == "" {
		delete(s.cfg.Stations, stationID)
	} else {
		s.cfg.Stations[stationID] = eventID
	}
	err := s.saveLocked(ctx)
	s.mu.Unlock()
	if err == nil {
		s.Step(ctx)
	}
	return err
}

// Hold keeps automatic mode away from a set the TO moved back to ready.
func (s *Service) Hold(key string) {
	s.mu.Lock()
	s.held[key] = true
	s.mu.Unlock()
}

// Release lets automatic mode call a held set again.
func (s *Service) Release(ctx context.Context, key string) {
	s.mu.Lock()
	delete(s.held, key)
	s.mu.Unlock()
	s.Step(ctx)
}

func (s *Service) saveLocked(ctx context.Context) error {
	return s.store.SetJSONSetting(ctx, settingKey, s.cfg)
}

// eventOfKey finds the event of a set key (groupID|identifier).
func (s *Service) eventOfKey(key string) string {
	g, _, _ := strings.Cut(key, "|")
	return groupEvents(s.poller.Snapshot())[g]
}

// Run re-plans whenever sets, the tournament or the outbox change, and at
// least every 15 seconds (waiting sets gain priority over time).
func (s *Service) Run(ctx context.Context) {
	seq := s.hub.Seq()
	s.Step(ctx)
	for {
		events, latest, _ := s.hub.Wait(ctx, seq, 15*time.Second)
		if ctx.Err() != nil {
			return
		}
		seq = latest
		relevant := len(events) == 0 // timeout: re-plan for aging
		for _, e := range events {
			switch e.Type {
			case "sets", "tournament", "outbox":
				relevant = true
			}
		}
		if !relevant {
			continue
		}
		// Let a burst of changes (a report moves several sets) settle.
		select {
		case <-ctx.Done():
			return
		case <-time.After(400 * time.Millisecond):
		}
		seq = s.hub.Seq()
		s.Step(ctx)
	}
}

// Step works out the order and calls sets for events in automatic mode.
func (s *Service) Step(ctx context.Context) {
	s.run.Lock()
	defer s.run.Unlock()

	snap := s.poller.Snapshot()
	s.mu.Lock()
	cfg := config{Auto: map[string]autoBy{}, Stations: map[string]string{}}
	for k, v := range s.cfg.Auto {
		cfg.Auto[k] = v
	}
	for k, v := range s.cfg.Stations {
		cfg.Stations[k] = v
	}
	held := map[string]bool{}
	for k := range s.held {
		held[k] = true
	}
	s.mu.Unlock()

	w := s.collect(ctx, snap, cfg)
	ranked := Rank(w.cands, s.now())

	st := State{Auto: map[string]string{}, Stations: cfg.Stations, Order: map[string][]string{}, Notes: map[string]string{}}
	auto := map[string]bool{}
	for id, by := range cfg.Auto {
		if w.events[id] {
			st.Auto[id] = by.Name
			auto[id] = true
		}
	}
	for _, c := range ranked {
		st.Order[c.EventID] = append(st.Order[c.EventID], c.Key)
	}
	for k := range held {
		st.Held = append(st.Held, k)
	}
	sort.Strings(st.Held)

	// Only sets automatic mode may call: started brackets, not held, no
	// unsettled conflict.
	var callable []Candidate
	for _, c := range ranked {
		if !auto[c.EventID] || held[c.Key] || !w.started[groupOf(c.Key)] || s.troubled(ctx, c.Key) {
			continue
		}
		callable = append(callable, c)
	}
	noStations := map[string]bool{}
	for id := range auto {
		noStations[id] = w.stations[id] == 0
	}
	plan := Plan(callable, w.free, w.busy, auto, noStations)

	planned := map[string]bool{}
	for _, a := range plan {
		planned[s.eventOfCand(ranked, a.Key)] = true
	}
	for id := range auto {
		if !planned[id] {
			st.Notes[id] = w.note(id, callable)
		}
	}
	s.publish(st)

	for _, a := range plan {
		by := cfg.Auto[s.eventOfCand(ranked, a.Key)]
		actor := actions.Actor{Session: by.Session, Name: "Auto · " + by.Name, Device: "auto"}
		g, ident, _ := strings.Cut(a.Key, "|")
		if _, err := s.actions.Do(ctx, actor, actions.Request{Kind: actions.KindCall, GroupID: g, Identifier: ident}); err != nil {
			log.Printf("auto: call %s: %v", a.Key, err)
			continue
		}
		if a.Station.ID == "" {
			continue // event without stations: players find a free setup
		}
		req := actions.Request{Kind: actions.KindStation, GroupID: g, Identifier: ident,
			Station: &actions.StationPayload{StationID: a.Station.ID, Number: a.Station.Number}}
		if _, err := s.actions.Do(ctx, actor, req); err != nil {
			log.Printf("auto: station %d for %s: %v", a.Station.Number, a.Key, err)
		}
	}
}

func (s *Service) eventOfCand(ranked []Candidate, key string) string {
	for _, c := range ranked {
		if c.Key == key {
			return c.EventID
		}
	}
	return ""
}

// troubled: the set has an action start.gg rejected or that conflicts; the
// TO sorts that out first.
func (s *Service) troubled(ctx context.Context, key string) bool {
	g, ident, _ := strings.Cut(key, "|")
	items, err := s.store.OpenActionsFor(ctx, g, ident)
	if err != nil {
		return true
	}
	for _, it := range items {
		if it.Status != store.OutboxPending {
			return true
		}
	}
	return false
}

func (s *Service) publish(st State) {
	b, _ := json.Marshal(st)
	s.mu.Lock()
	s.state = st
	changed := string(b) != string(s.last)
	s.last = b
	s.mu.Unlock()
	if changed {
		s.hub.Publish("schedule", st)
	}
}

func (s *Service) baseStateLocked() State {
	st := State{Auto: map[string]string{}, Stations: s.cfg.Stations, Order: map[string][]string{}, Notes: map[string]string{}}
	for id, by := range s.cfg.Auto {
		st.Auto[id] = by.Name
	}
	return st
}

// world is everything one planning step looks at.
type world struct {
	events   map[string]bool // selected events
	cands    []Candidate
	started  map[string]bool // group ID → bracket started
	busy     map[string]bool // players in a called or running set
	free     []Station       // stations without a called or running set
	stations map[string]int  // event ID → stations it may use (own + shared)
	waiting  map[string]bool // event ID → has sets blocked by busy players
	unstart  map[string]bool // event ID → has a bracket not started yet
}

func (s *Service) collect(ctx context.Context, snap syncer.TournamentSnapshot, cfg config) world {
	w := world{events: map[string]bool{}, started: map[string]bool{}, busy: map[string]bool{},
		stations: map[string]int{}, waiting: map[string]bool{}, unstart: map[string]bool{}}
	ov := snap.Overview
	if ov == nil {
		return w
	}
	for _, id := range snap.Config.EventIDs {
		w.events[id] = true
	}
	ge := groupEvents(snap)
	usersOf := s.poller.UsersOfEntrant
	busyStations := map[string]bool{}
	type groupSets struct {
		id, event string
		sets      []*startgg.SetFields
	}
	var groups []groupSets
	for _, g := range s.poller.WatchedGroups() {
		rows, err := s.store.GroupSets(ctx, g)
		if err != nil {
			continue
		}
		gs := groupSets{id: g, event: ge[g]}
		for _, r := range rows {
			var set startgg.SetFields
			if json.Unmarshal(r.Data, &set) == nil {
				gs.sets = append(gs.sets, &set)
			}
		}
		groups = append(groups, gs)
		for _, set := range gs.sets {
			switch deref(set.State) {
			case startgg.SetStateCalled, startgg.SetStateInProgress:
				for _, n := range names(set, usersOf) {
					w.busy[n] = true
				}
				if set.Station != nil && set.Station.Id != nil {
					busyStations[string(*set.Station.Id)] = true
				}
			}
		}
	}

	now := s.now()
	for _, gs := range groups {
		w.started[gs.id] = started(gs.sets)
		if !w.started[gs.id] {
			w.unstart[gs.event] = true
		}
		levels := Levels(gs.sets)
		start, lastDone := times(gs.sets, now, usersOf)
		var cands []Candidate
		for _, set := range gs.sets {
			ps := names(set, usersOf)
			if deref(set.State) != startgg.SetStateCreated || entrants(set) != 2 || len(ps) < 2 || set.Id == nil {
				continue
			}
			ready := start
			for _, p := range ps {
				ready = max(ready, lastDone[p])
			}
			cands = append(cands, Candidate{
				Key:     gs.id + "|" + deref(set.Identifier),
				EventID: gs.event,
				Level:   levels[string(*set.Id)],
				ReadyAt: ready,
				Players: ps,
				Order:   callOrder(set),
			})
			if anyTaken(ps, w.busy) {
				w.waiting[gs.event] = true
			}
		}
		w.cands = append(w.cands, cands...)
	}

	if ov.Stations != nil {
		for _, n := range ov.Stations.Nodes {
			if n == nil || n.Id == nil {
				continue
			}
			id := string(*n.Id)
			ev := cfg.Stations[id]
			if !w.events[ev] {
				ev = "" // its event is no longer selected: shared
			}
			if ev == "" {
				for e := range w.events {
					w.stations[e]++
				}
			} else {
				w.stations[ev]++
			}
			if !busyStations[id] {
				w.free = append(w.free, Station{ID: id, Number: deref(n.Number), EventID: ev})
			}
		}
	}
	return w
}

// note says why an event in automatic mode got nothing called.
func (w world) note(eventID string, callable []Candidate) string {
	n := 0
	for _, c := range callable {
		if c.EventID == eventID {
			n++
		}
	}
	switch {
	case n == 0 && w.unstart[eventID]:
		return "Start the bracket; automatic mode takes over from there."
	case n == 0:
		return ""
	case w.stations[eventID] == 0:
		return "Waiting for players still in other sets."
	case w.waiting[eventID]:
		return "Waiting for a free station or for players still in other sets."
	default:
		return "Waiting for a free station."
	}
}

// groupEvents maps phase group IDs to their event.
func groupEvents(snap syncer.TournamentSnapshot) map[string]string {
	out := map[string]string{}
	if snap.Overview == nil {
		return out
	}
	for _, e := range snap.Overview.Events {
		if e == nil || e.Id == nil {
			continue
		}
		for _, ph := range e.Phases {
			if ph == nil || ph.PhaseGroups == nil {
				continue
			}
			for _, g := range ph.PhaseGroups.Nodes {
				if g != nil && g.Id != nil {
					out[string(*g.Id)] = string(*e.Id)
				}
			}
		}
	}
	return out
}

func groupOf(key string) string {
	g, _, _ := strings.Cut(key, "|")
	return g
}

// started: start.gg created the real sets, or something was called, played
// or reported.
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

// times returns when the bracket started (its first set) and, per player,
// when their last set ended.
func times(sets []*startgg.SetFields, now int64, usersOf func(string) []string) (int64, map[string]int64) {
	start := now
	last := map[string]int64{}
	for _, set := range sets {
		if t := deref(set.StartedAt); t > 0 {
			start = min(start, t)
		}
		if t := deref(set.CompletedAt); t > 0 {
			start = min(start, t)
			if deref(set.State) == startgg.SetStateCompleted {
				for _, n := range names(set, usersOf) {
					last[n] = max(last[n], t)
				}
			}
		}
	}
	return start, last
}

// names of the people in a set, as cross-event keys: two in singles, four
// in doubles. A person is their start.gg user where the roster knows it,
// else their tag: a team's name is its tags ("mike / Pippo"). So the same
// person in singles and doubles is never called twice at once.
func names(set *startgg.SetFields, usersOf func(entrantID string) []string) []string {
	var out []string
	for _, sl := range set.Slots {
		if sl == nil || sl.Entrant == nil {
			continue
		}
		var users []string
		if sl.Entrant.Id != nil && usersOf != nil {
			users = usersOf(string(*sl.Entrant.Id))
		}
		if len(users) > 0 {
			for _, u := range users {
				out = append(out, "user:"+u)
			}
			continue
		}
		for _, tag := range strings.Split(deref(sl.Entrant.Name), " / ") {
			if k := PlayerKey(tag); k != "" {
				out = append(out, k)
			}
		}
	}
	return out
}

// entrants counts the filled slots of a set.
func entrants(set *startgg.SetFields) int {
	n := 0
	for _, sl := range set.Slots {
		if sl != nil && sl.Entrant != nil {
			n++
		}
	}
	return n
}

// callOrder: earlier rounds first, winners side before losers side, then
// A, B, … AA. Lower is earlier.
func callOrder(set *startgg.SetFields) int {
	r := deref(set.Round)
	abs := r
	side := 0
	if r < 0 {
		abs, side = -r, 1
	}
	ident := deref(set.Identifier)
	n := 0
	for _, ch := range ident {
		n = n*27 + int(ch-'A'+1)
	}
	return abs*10_000_000 + side*1_000_000 + n
}

// String is for logs.
func (a Assignment) String() string { return fmt.Sprintf("%s → station %d", a.Key, a.Station.Number) }
