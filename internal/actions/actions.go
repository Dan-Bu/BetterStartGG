// Package actions turns TO and player actions (call, start, report, DQ,
// reset) into start.gg mutations via a durable outbox.
//
// Every action is first written to the outbox together with its optimistic
// local effect, so it shows on every device immediately and survives
// restarts and internet outages. A worker sends pending actions to start.gg
// in order. If start.gg changed the set in the meantime in a way that
// contradicts the action (e.g. someone reported a different winner in the
// start.gg app), the action becomes a conflict for the TO to resolve.
package actions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strconv"
	"sync"
	"time"

	"github.com/Dan-Bu/BetterStartGG/internal/bracket"
	"github.com/Dan-Bu/BetterStartGG/internal/live"
	"github.com/Dan-Bu/BetterStartGG/internal/startgg"
	"github.com/Dan-Bu/BetterStartGG/internal/store"
	"github.com/Dan-Bu/BetterStartGG/internal/syncer"
)

// Kinds of actions.
const (
	KindCall   = "call"
	KindStart  = "start"
	KindReport = "report"
	KindReset  = "reset"
	// KindUncall takes a called set back to "ready to call".
	KindUncall = "uncall"
	// KindUnstart takes a running set back to "called".
	KindUnstart = "unstart"
	// KindStation assigns the set to a station (setup).
	KindStation = "station"
)

// Request is what a device asks for.
type Request struct {
	Kind       string          `json:"kind"`
	GroupID    string          `json:"groupId"`
	Identifier string          `json:"identifier"`
	Report     *ReportPayload  `json:"report,omitempty"`
	Station    *StationPayload `json:"station,omitempty"`
}

// StationPayload names the station a set is assigned to.
type StationPayload struct {
	StationID string `json:"stationId"`
	Number    int    `json:"number"`
}

// ReportPayload is the result of a set.
type ReportPayload struct {
	WinnerID string `json:"winnerId"` // entrant ID
	// Games won per entrant ID (optional; e.g. {"123": 2, "456": 1}).
	Scores map[string]int `json:"scores,omitempty"`
	IsDQ   bool           `json:"isDQ,omitempty"`
	// Force is set when the TO resolves a conflict with "keep ours": the
	// result then overwrites whatever start.gg has.
	Force bool `json:"force,omitempty"`
}

// Actor is who requested an action.
type Actor struct {
	Session string // session id hash, or "dev" for the developer token
	Name    string
	Device  string
}

// ClientFor returns a start.gg client acting with the given session's token.
type ClientFor func(ctx context.Context, session string) (*startgg.Client, error)

// ErrInvalid marks requests that make no sense for the set's current state.
var ErrInvalid = errors.New("invalid action")

// Service owns the outbox.
type Service struct {
	store     *store.Store
	poller    *syncer.Poller
	hub       *live.Hub
	clientFor ClientFor
	wake      chan struct{}

	// stationsFor narrows the stations a group may use (its event's own and
	// the shared ones); nil: all.
	stationsFor func(groupID string, all []Station) []Station

	mu      sync.Mutex
	started map[string]time.Time // groups this outbox started (first action on preview sets)
	realIDs map[string]groupIDs  // recently fetched set IDs of started groups
}

type groupIDs struct {
	ids map[string]startgg.ID // identifier → real set ID
	at  time.Time
}

// errGroupStarting: we started the group, but start.gg does not show its real
// sets yet. The action stays first in line and is tried again shortly.
var errGroupStarting = errors.New("waiting for start.gg to create the bracket's sets")

// New creates the service and hooks it into the poller.
func New(st *store.Store, p *syncer.Poller, hub *live.Hub, clientFor ClientFor) *Service {
	s := &Service{
		store: st, poller: p, hub: hub, clientFor: clientFor, wake: make(chan struct{}, 1),
		started: map[string]time.Time{}, realIDs: map[string]groupIDs{},
	}
	p.SetRemoteFilter(s.filterRemote)
	return s
}

// Do validates a request, applies it locally and queues it for start.gg.
func (s *Service) Do(ctx context.Context, actor Actor, req Request) (store.OutboxItem, error) {
	row, err := s.store.GetSet(ctx, req.GroupID, req.Identifier)
	if err != nil {
		return store.OutboxItem{}, fmt.Errorf("%w: set %s/%s not found", ErrInvalid, req.GroupID, req.Identifier)
	}
	var set startgg.SetFields
	if err := json.Unmarshal(row.Data, &set); err != nil {
		return store.OutboxItem{}, err
	}
	if err := validate(&set, req); err != nil {
		return store.OutboxItem{}, err
	}
	payload := []byte("{}")
	switch {
	case req.Report != nil:
		payload, _ = json.Marshal(req.Report)
	case req.Station != nil:
		payload, _ = json.Marshal(req.Station)
	}

	apply(&set, req)
	data, err := json.Marshal(&set)
	if err != nil {
		return store.OutboxItem{}, err
	}
	local := row
	local.State = deref(set.State)
	local.Data = data
	// Advance the bracket locally: the next sets get their players now,
	// even while start.gg is unreachable.
	rows, err := s.progress(ctx, req.GroupID, []store.SetRow{local})
	if err != nil {
		return store.OutboxItem{}, err
	}

	item := store.OutboxItem{
		Kind:         req.Kind,
		GroupID:      req.GroupID,
		Identifier:   req.Identifier,
		Payload:      payload,
		ActorSession: actor.Session,
		ActorName:    actor.Name,
		BaseState:    row.State,
		BaseWinner:   winnerOf(row.Data),
	}
	item, err = s.store.Enqueue(ctx, item, rows...)
	if err != nil {
		return item, err
	}
	_ = s.store.Audit(ctx, actor.Name, actor.Device, req.Kind, map[string]any{
		"outboxId": item.ID, "groupId": req.GroupID, "set": req.Identifier, "report": req.Report,
	})
	s.poller.PublishSets(rows)
	s.publishOutbox(ctx)
	if req.Kind == KindReport || req.Kind == KindReset {
		s.dropClaim(ctx, req.GroupID, req.Identifier) // a player's report is settled now
	}
	s.Wake()
	return item, nil
}

// Resolve settles a conflict: keep=true sends our action anyway (overwriting
// start.gg), keep=false discards it and takes start.gg's version.
func (s *Service) Resolve(ctx context.Context, actor Actor, id int64, keep bool) error {
	it, err := s.store.OutboxByID(ctx, id)
	if err != nil {
		return err
	}
	if it.Status != store.OutboxConflict && it.Status != store.OutboxFailed {
		return fmt.Errorf("%w: action %d is %s", ErrInvalid, id, it.Status)
	}
	if keep {
		if it.ActorSession != actor.Session {
			// Retried by a TO: send it with the TO's login (a player's may
			// lack the rights that made it fail).
			name := fmt.Sprintf("%s (approved by %s)", it.ActorName, actor.Name)
			if err := s.store.SetOutboxActor(ctx, id, actor.Session, name); err != nil {
				return err
			}
		}
		if it.Kind == KindReport {
			var rp ReportPayload
			_ = json.Unmarshal(it.Payload, &rp)
			rp.Force = true
			b, _ := json.Marshal(rp)
			if err := s.store.SetOutboxPayload(ctx, id, b); err != nil {
				return err
			}
		}
		err = s.store.SetOutboxStatus(ctx, id, store.OutboxPending, "")
	} else {
		err = s.store.SetOutboxStatus(ctx, id, store.OutboxCancelled, "")
		if err == nil {
			// Take start.gg's version of the set again.
			go func() {
				c, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				if err := s.poller.SyncGroup(c, it.GroupID, startgg.PriorityInteractive); err != nil {
					log.Printf("outbox: resync after discard: %v", err)
				}
			}()
		}
	}
	if err != nil {
		return err
	}
	_ = s.store.Audit(ctx, actor.Name, actor.Device, "resolve", map[string]any{"outboxId": id, "keep": keep})
	s.publishOutbox(ctx)
	s.Wake()
	return nil
}

// Wake makes the worker look for pending actions now.
func (s *Service) Wake() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Run sends pending actions until ctx ends.
func (s *Service) Run(ctx context.Context) {
	backoff := 5 * time.Second
	for {
		it, err := s.store.NextPending(ctx)
		if errors.Is(err, store.ErrNotFound) {
			if !s.sleep(ctx, time.Minute) {
				return
			}
			continue
		}
		if err != nil {
			log.Printf("outbox: %v", err)
			if !s.sleep(ctx, backoff) {
				return
			}
			continue
		}

		err = s.send(ctx, it)
		if err != nil && !s.stillPending(ctx, it.ID) {
			// A poll saw start.gg already showing the result, or the TO
			// resolved it meanwhile: the error no longer matters.
			err = nil
		}
		switch kind := startgg.KindOf(err); {
		case err == nil:
			backoff = 5 * time.Second
			s.poller.ReportResult(nil)
		case errors.Is(err, errGroupStarting):
			_ = s.store.SetOutboxStatus(ctx, it.ID, store.OutboxPending, err.Error())
			s.publishOutbox(ctx)
			if !s.sleep(ctx, 5*time.Second) {
				return
			}
		case kind == startgg.KindNetwork || kind == startgg.KindRateLimit:
			// Offline or throttled: keep it pending, try again later.
			_ = s.store.SetOutboxStatus(ctx, it.ID, store.OutboxPending, err.Error())
			s.poller.ReportResult(err)
			s.publishOutbox(ctx)
			if !s.sleep(ctx, backoff) {
				return
			}
			if backoff < time.Minute {
				backoff *= 2
			}
		case kind == startgg.KindAuth:
			// start.gg refused this login (expired, or a player without
			// reporting rights). Waiting would block every later action, so
			// hand it to the TO: "Retry" sends it with the TO's login.
			_ = s.store.SetOutboxStatus(ctx, it.ID, store.OutboxFailed,
				"start.gg refused the login of "+it.ActorName+": "+err.Error())
			s.publishOutbox(ctx)
		default:
			// start.gg rejected it (e.g. set already completed): the TO decides.
			log.Printf("outbox: action %d rejected: %v", it.ID, err)
			_ = s.store.SetOutboxStatus(ctx, it.ID, store.OutboxFailed, err.Error())
			s.publishOutbox(ctx)
		}
	}
}

func (s *Service) sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-s.wake:
		return true
	case <-time.After(d):
		return true
	}
}

// send performs one action on start.gg.
func (s *Service) send(ctx context.Context, it store.OutboxItem) error {
	row, err := s.store.GetSet(ctx, it.GroupID, it.Identifier)
	if err != nil {
		return err
	}
	client, err := s.clientFor(ctx, it.ActorSession)
	if err != nil {
		return &startgg.Error{Kind: startgg.KindAuth, Message: err.Error()}
	}
	ctx = startgg.WithPriority(ctx, startgg.PriorityMutation)
	setID, err := s.resolveID(ctx, it.GroupID, it.Identifier, startgg.ID(row.ID))
	if err != nil {
		return err
	}

	var report ReportPayload
	_ = json.Unmarshal(it.Payload, &report)

	// A previous attempt failed on the network: it may have been applied.
	// Check before sending again, so nothing is reported twice.
	if it.Attempts > 0 && !setID.IsPreview() {
		if resp, err := startgg.SetByID(ctx, client, setID); err == nil && resp.Set != nil {
			if satisfied(it.Kind, it.Payload, &resp.Set.SetFields) {
				return s.finish(ctx, it, []*startgg.SetFields{&resp.Set.SetFields})
			}
		} else if err != nil {
			return err
		}
	}

	var sets []*startgg.SetFields
	switch it.Kind {
	case KindCall:
		resp, err := startgg.MarkSetCalled(ctx, client, setID)
		if err != nil {
			return err
		}
		if resp.MarkSetCalled != nil {
			sets = append(sets, &resp.MarkSetCalled.SetFields)
		}
	case KindStart:
		resp, err := startgg.MarkSetInProgress(ctx, client, setID)
		if err != nil {
			return err
		}
		if resp.MarkSetInProgress != nil {
			sets = append(sets, &resp.MarkSetInProgress.SetFields)
		}
	case KindReport:
		winner := startgg.ID(report.WinnerID)
		dq := report.IsDQ
		games := gameData(&report, row.Data)
		update := false
		if report.Force && !setID.IsPreview() {
			// Overwrite only if start.gg already has a result; our local copy
			// always looks completed after a local report.
			resp, err := startgg.SetByID(ctx, client, setID)
			if err != nil {
				return err
			}
			update = resp.Set != nil && deref(resp.Set.State) == startgg.SetStateCompleted
		}
		if update {
			resp, err := startgg.UpdateBracketSet(ctx, client, setID, &winner, &dq, games)
			if err != nil {
				return err
			}
			if resp.UpdateBracketSet != nil {
				sets = append(sets, &resp.UpdateBracketSet.SetFields)
			}
		} else {
			resp, err := startgg.ReportBracketSet(ctx, client, setID, &winner, &dq, games)
			if err != nil {
				return err
			}
			for _, x := range resp.ReportBracketSet {
				if x != nil {
					sets = append(sets, &x.SetFields)
				}
			}
		}
	case KindReset:
		all := true
		resp, err := startgg.ResetSet(ctx, client, setID, &all)
		if err != nil {
			return err
		}
		if resp.ResetSet != nil {
			sets = append(sets, &resp.ResetSet.SetFields)
		}
	case KindUncall, KindUnstart:
		// start.gg has no "uncall"/"unstart": reset the set (it has no
		// result, so nothing depends on it), then call it again if it
		// should stay called, and put it back on its station.
		// Never reset a set someone has reported meanwhile.
		if !setID.IsPreview() {
			now, err := startgg.SetByID(ctx, client, setID)
			if err != nil {
				return err
			}
			if now.Set != nil && deref(now.Set.State) == startgg.SetStateCompleted {
				return errors.New("start.gg already has a result for this set; not undoing it")
			}
		}
		none := false
		resp, err := startgg.ResetSet(ctx, client, setID, &none)
		if err != nil {
			return err
		}
		var cur *startgg.SetFields
		if resp.ResetSet != nil {
			cur = &resp.ResetSet.SetFields
		}
		if it.Kind == KindUnstart {
			called, err := startgg.MarkSetCalled(ctx, client, setID)
			if err != nil {
				return err
			}
			if called.MarkSetCalled != nil {
				cur = &called.MarkSetCalled.SetFields
			}
			var local startgg.SetFields
			_ = json.Unmarshal(row.Data, &local)
			if st := local.Station; st != nil && st.Id != nil && cur != nil && (cur.Station == nil || cur.Station.Id == nil) {
				back, err := startgg.AssignStation(ctx, client, setID, *st.Id)
				if err != nil {
					return err
				}
				if back.AssignStation != nil {
					cur = &back.AssignStation.SetFields
				}
			}
		}
		if cur != nil {
			sets = append(sets, cur)
		}
	case KindStation:
		var sp StationPayload
		_ = json.Unmarshal(it.Payload, &sp)
		resp, err := startgg.AssignStation(ctx, client, setID, startgg.ID(sp.StationID))
		if err != nil {
			return err
		}
		if resp.AssignStation != nil {
			sets = append(sets, &resp.AssignStation.SetFields)
		}
	default:
		return fmt.Errorf("%w: unknown kind %q", ErrInvalid, it.Kind)
	}
	return s.finish(ctx, it, sets)
}

// resolveID swaps a preview set ID for the real one once the group has
// started on start.gg. Our local copy can keep the preview ID for a while
// (the set has open actions, so polls don't replace it), and the first action
// on a group starts it, so every later action of a batch needs this.
func (s *Service) resolveID(ctx context.Context, groupID, ident string, id startgg.ID) (startgg.ID, error) {
	if !id.IsPreview() {
		return id, nil
	}
	s.mu.Lock()
	cached, ok := s.realIDs[groupID]
	startedAt, weStarted := s.started[groupID]
	s.mu.Unlock()
	if ok && time.Since(cached.at) < 30*time.Second {
		if real := cached.ids[ident]; real != "" && !real.IsPreview() {
			return real, nil
		}
	}
	ids, err := s.poller.SetIDs(ctx, groupID)
	if err != nil {
		return "", err
	}
	if real := ids[ident]; real != "" && !real.IsPreview() {
		s.mu.Lock()
		s.realIDs[groupID] = groupIDs{ids: ids, at: time.Now()}
		s.mu.Unlock()
		return real, nil
	}
	if weStarted && time.Since(startedAt) < 10*time.Minute {
		return "", errGroupStarting
	}
	return id, nil // not started yet: this action starts it
}

// finish marks the action done and stores start.gg's answer.
func (s *Service) finish(ctx context.Context, it store.OutboxItem, sets []*startgg.SetFields) error {
	if row, err := s.store.GetSet(ctx, it.GroupID, it.Identifier); err == nil && startgg.ID(row.ID).IsPreview() {
		s.mu.Lock()
		if _, ok := s.started[it.GroupID]; !ok {
			s.started[it.GroupID] = time.Now()
		}
		s.mu.Unlock()
		// The first action on a group starts it on start.gg: every set gets
		// its real ID. Fetch them so later actions use real IDs.
		defer func() {
			go func() {
				c, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				_ = s.poller.SyncGroup(c, it.GroupID, startgg.PriorityInteractive)
			}()
		}()
	}
	if err := s.store.SetOutboxStatus(ctx, it.ID, store.OutboxDone, ""); err != nil {
		return err
	}
	if err := s.poller.StoreAuthoritative(ctx, it.GroupID, sets); err != nil {
		return err
	}
	s.publishOutbox(ctx)
	return nil
}

// filterRemote runs on every poll: sets with open local actions are not
// overwritten by start.gg's (possibly stale) version. If start.gg already
// shows what the actions wanted, they are done; if it shows a contradicting
// result, they become conflicts.
func (s *Service) filterRemote(ctx context.Context, rows []store.SetRow) []store.SetRow {
	remap := s.newIDs(ctx, rows)
	out := rows[:0]
	changed := false
	for _, r := range rows {
		open, err := s.store.OpenActionsFor(ctx, r.GroupID, r.Identifier)
		if err != nil || len(open) == 0 {
			out = append(out, r)
			continue
		}
		var remote startgg.SetFields
		if err := json.Unmarshal(r.Data, &remote); err != nil {
			continue
		}
		allDone := true
		for _, it := range open {
			var rp ReportPayload
			_ = json.Unmarshal(it.Payload, &rp)
			switch {
			case it.Status != store.OutboxConflict && satisfied(it.Kind, it.Payload, &remote) && !rp.Force:
				_ = s.store.SetOutboxStatus(ctx, it.ID, store.OutboxDone, "")
				changed = true
			case it.Status != store.OutboxConflict && contradicts(it, &rp, &remote):
				_ = s.store.SetOutboxStatus(ctx, it.ID, store.OutboxConflict,
					"start.gg shows a different result for this set")
				changed = true
				allDone = false
			default:
				allDone = false
			}
		}
		if allDone {
			out = append(out, r)
		} else if row, ok := s.withNewIDs(ctx, r.GroupID, r.Identifier, remap); ok {
			// Keep our version, but with start.gg's new IDs: the other sets
			// of the group now point at the real IDs, and a set left on its
			// preview ID would drop out of the bracket tree.
			out = append(out, row)
		}
	}
	if changed {
		s.publishOutbox(ctx)
	}
	return s.reprogress(ctx, out)
}

// newIDs maps the preview IDs of stored sets to the real IDs start.gg now
// reports for them (same group and identifier): a group just started.
func (s *Service) newIDs(ctx context.Context, rows []store.SetRow) map[string]string {
	remap := map[string]string{}
	stored := map[string]map[string]string{} // group → identifier → stored ID
	for _, r := range rows {
		if startgg.ID(r.ID).IsPreview() {
			continue
		}
		ids, ok := stored[r.GroupID]
		if !ok {
			ids = map[string]string{}
			if rs, err := s.store.GroupSets(ctx, r.GroupID); err == nil {
				for _, sr := range rs {
					ids[sr.Identifier] = sr.ID
				}
			}
			stored[r.GroupID] = ids
		}
		if old := ids[r.Identifier]; old != r.ID && startgg.ID(old).IsPreview() {
			remap[old] = r.ID
		}
	}
	return remap
}

// withNewIDs returns the stored set with preview IDs (its own and those of
// the sets feeding it) swapped for real ones; false if nothing changed.
func (s *Service) withNewIDs(ctx context.Context, groupID, ident string, remap map[string]string) (store.SetRow, bool) {
	if len(remap) == 0 {
		return store.SetRow{}, false
	}
	row, err := s.store.GetSet(ctx, groupID, ident)
	if err != nil {
		return store.SetRow{}, false
	}
	var set startgg.SetFields
	if err := json.Unmarshal(row.Data, &set); err != nil {
		return store.SetRow{}, false
	}
	changed := false
	if set.Id != nil {
		if real, ok := remap[string(*set.Id)]; ok {
			set.Id = ptr(startgg.ID(real))
			changed = true
		}
	}
	for _, sl := range set.Slots {
		if sl == nil || sl.PrereqId == nil {
			continue
		}
		if real, ok := remap[*sl.PrereqId]; ok {
			sl.PrereqId = ptr(real)
			changed = true
		}
	}
	if !changed {
		return store.SetRow{}, false
	}
	data, err := json.Marshal(&set)
	if err != nil {
		return store.SetRow{}, false
	}
	row.Data = data
	if set.Id != nil {
		row.ID = string(*set.Id)
	}
	return row, true
}

// OutboxEvent is broadcast whenever the outbox changes.
type OutboxEvent struct {
	Pending   int                `json:"pending"`
	Conflicts int                `json:"conflicts"`
	Failed    int                `json:"failed"`
	Items     []store.OutboxItem `json:"items"`
}

// Snapshot returns the current outbox state.
func (s *Service) Snapshot(ctx context.Context) OutboxEvent {
	items, err := s.store.ListOutbox(ctx, 20)
	if err != nil {
		log.Printf("outbox: list: %v", err)
	}
	ev := OutboxEvent{Items: items}
	if ev.Items == nil {
		ev.Items = []store.OutboxItem{}
	}
	for _, it := range items {
		switch it.Status {
		case store.OutboxPending:
			ev.Pending++
		case store.OutboxConflict:
			ev.Conflicts++
		case store.OutboxFailed:
			ev.Failed++
		}
	}
	return ev
}

func (s *Service) publishOutbox(ctx context.Context) {
	s.hub.Publish("outbox", s.Snapshot(ctx))
}

// ---------------------------------------------------------------------------
// Rules
// ---------------------------------------------------------------------------

func validate(set *startgg.SetFields, req Request) error {
	state := deref(set.State)
	entrants := entrantIDs(set)
	switch req.Kind {
	case KindCall:
		if state != startgg.SetStateCreated {
			return fmt.Errorf("%w: only waiting sets can be called", ErrInvalid)
		}
		if len(entrants) < 2 {
			return fmt.Errorf("%w: both players must be known", ErrInvalid)
		}
	case KindStart:
		if state != startgg.SetStateCreated && state != startgg.SetStateCalled {
			return fmt.Errorf("%w: set already started or done", ErrInvalid)
		}
		if len(entrants) < 2 {
			return fmt.Errorf("%w: both players must be known", ErrInvalid)
		}
	case KindReport:
		if req.Report == nil {
			return fmt.Errorf("%w: missing result", ErrInvalid)
		}
		if len(entrants) < 2 {
			return fmt.Errorf("%w: both players must be known", ErrInvalid)
		}
		if !contains(entrants, req.Report.WinnerID) {
			return fmt.Errorf("%w: winner is not in this set", ErrInvalid)
		}
		for id, games := range req.Report.Scores {
			if !contains(entrants, id) || games < 0 || games > 20 {
				return fmt.Errorf("%w: bad score", ErrInvalid)
			}
		}
		if state == startgg.SetStateCompleted && !req.Report.Force {
			return fmt.Errorf("%w: set already has a result; reset it first", ErrInvalid)
		}
	case KindReset:
		if state == startgg.SetStateCreated {
			return fmt.Errorf("%w: nothing to reset", ErrInvalid)
		}
	case KindUncall:
		if state != startgg.SetStateCalled {
			return fmt.Errorf("%w: only called sets can go back to ready", ErrInvalid)
		}
	case KindUnstart:
		if state != startgg.SetStateInProgress {
			return fmt.Errorf("%w: only running sets can go back to called", ErrInvalid)
		}
	case KindStation:
		if req.Station == nil || req.Station.StationID == "" {
			return fmt.Errorf("%w: missing station", ErrInvalid)
		}
		if state == startgg.SetStateCompleted {
			return fmt.Errorf("%w: set already finished", ErrInvalid)
		}
	default:
		return fmt.Errorf("%w: unknown action %q", ErrInvalid, req.Kind)
	}
	return nil
}

// apply changes the local copy of the set the way start.gg will.
func apply(set *startgg.SetFields, req Request) {
	switch req.Kind {
	case KindCall:
		set.State = ptr(startgg.SetStateCalled)
	case KindStart:
		set.State = ptr(startgg.SetStateInProgress)
		if set.StartedAt == nil {
			set.StartedAt = ptr(time.Now().Unix())
		}
	case KindReport:
		rp := req.Report
		set.State = ptr(startgg.SetStateCompleted)
		w, _ := strconv.Atoi(rp.WinnerID)
		set.WinnerId = ptr(w)
		set.CompletedAt = ptr(time.Now().Unix())
		if rp.IsDQ {
			set.DisplayScore = ptr("DQ")
		} else {
			set.DisplayScore = nil
		}
		for _, sl := range set.Slots {
			if sl == nil || sl.Entrant == nil || sl.Entrant.Id == nil {
				continue
			}
			id := string(*sl.Entrant.Id)
			score := -1 // shown as W/L
			if rp.IsDQ {
				if id != rp.WinnerID {
					score = -1
				}
			} else if g, ok := rp.Scores[id]; ok {
				score = g
			}
			if sl.Standing == nil {
				sl.Standing = &startgg.SetFieldsSlotsSetSlotStanding{}
			}
			v := float64(score)
			sl.Standing.Stats = &startgg.SetFieldsSlotsSetSlotStandingStats{
				Score: &startgg.SetFieldsSlotsSetSlotStandingStatsScore{Value: &v},
			}
		}
	case KindReset:
		set.State = ptr(startgg.SetStateCreated)
		set.WinnerId = nil
		set.DisplayScore = nil
		set.StartedAt = nil
		set.CompletedAt = nil
		for _, sl := range set.Slots {
			if sl != nil {
				sl.Standing = nil
			}
		}
	case KindUncall:
		set.State = ptr(startgg.SetStateCreated)
	case KindUnstart:
		set.State = ptr(startgg.SetStateCalled)
		set.StartedAt = nil
	case KindStation:
		n := req.Station.Number
		set.Station = &startgg.SetFieldsStationStations{Id: ptr(startgg.ID(req.Station.StationID)), Number: &n}
	}
}

// satisfied: start.gg already shows what the action wanted.
func satisfied(kind string, payload json.RawMessage, set *startgg.SetFields) bool {
	var rp ReportPayload
	_ = json.Unmarshal(payload, &rp)
	state := deref(set.State)
	switch kind {
	case KindCall:
		return state == startgg.SetStateCalled || state == startgg.SetStateInProgress || state == startgg.SetStateCompleted
	case KindStart:
		return state == startgg.SetStateInProgress || state == startgg.SetStateCompleted
	case KindReport:
		return state == startgg.SetStateCompleted && strconv.Itoa(deref(set.WinnerId)) == rp.WinnerID
	case KindReset, KindUncall:
		return state == startgg.SetStateCreated
	case KindUnstart:
		return state == startgg.SetStateCalled
	case KindStation:
		var sp StationPayload
		_ = json.Unmarshal(payload, &sp)
		return set.Station != nil && set.Station.Id != nil && string(*set.Station.Id) == sp.StationID
	}
	return false
}

// contradicts: start.gg shows a completed result our pending action would
// silently overwrite or that makes it pointless.
func contradicts(it store.OutboxItem, rp *ReportPayload, remote *startgg.SetFields) bool {
	if rp.Force || deref(remote.State) != startgg.SetStateCompleted {
		return false
	}
	switch it.Kind {
	case KindUncall, KindUnstart:
		return true // reported meanwhile: going back would erase the result
	case KindReport:
		return strconv.Itoa(deref(remote.WinnerId)) != rp.WinnerID
	case KindReset:
		// Someone (re)reported the set after we decided to reset it.
		base := int64(-1)
		if it.BaseWinner != nil {
			base = *it.BaseWinner
		}
		return it.BaseState != startgg.SetStateCompleted || int64(deref(remote.WinnerId)) != base
	}
	return false
}

// gameData turns "2-1" scores into per-game results start.gg understands.
// The order of games is unknown, so the loser's wins come first.
func gameData(rp *ReportPayload, setData json.RawMessage) []*startgg.BracketSetGameDataInput {
	if rp.IsDQ || len(rp.Scores) == 0 {
		return nil
	}
	var set startgg.SetFields
	if json.Unmarshal(setData, &set) != nil {
		return nil
	}
	loser := ""
	for _, id := range entrantIDs(&set) {
		if id != rp.WinnerID {
			loser = id
		}
	}
	var games []*startgg.BracketSetGameDataInput
	n := 1
	add := func(id string, count int) {
		for i := 0; i < count; i++ {
			w := startgg.ID(id)
			games = append(games, &startgg.BracketSetGameDataInput{WinnerId: &w, GameNum: n})
			n++
		}
	}
	add(loser, rp.Scores[loser])
	add(rp.WinnerID, rp.Scores[rp.WinnerID])
	return games
}

func entrantIDs(set *startgg.SetFields) []string {
	var ids []string
	for _, sl := range set.Slots {
		if sl != nil && sl.Entrant != nil && sl.Entrant.Id != nil && *sl.Entrant.Id != "" {
			ids = append(ids, string(*sl.Entrant.Id))
		}
	}
	return ids
}

func winnerOf(data json.RawMessage) *int64 {
	var s struct {
		WinnerID *int64 `json:"winnerId"`
	}
	_ = json.Unmarshal(data, &s)
	return s.WinnerID
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func ptr[T any](v T) *T { return &v }

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

func (s *Service) stillPending(ctx context.Context, id int64) bool {
	it, err := s.store.OutboxByID(ctx, id)
	return err == nil && it.Status == store.OutboxPending
}

// reprogress re-applies local bracket progress to start.gg's data for groups
// that still have actions waiting, so players already advanced locally do
// not jump back until start.gg has the results.
func (s *Service) reprogress(ctx context.Context, rows []store.SetRow) []store.SetRow {
	groups, err := s.store.GroupsWithOpenActions(ctx)
	if err != nil || len(groups) == 0 {
		return rows
	}
	byGroup := map[string][]store.SetRow{}
	var out []store.SetRow
	for _, r := range rows {
		if groups[r.GroupID] {
			byGroup[r.GroupID] = append(byGroup[r.GroupID], r)
		} else {
			out = append(out, r)
		}
	}
	for g, rs := range byGroup {
		advanced, err := s.progress(ctx, g, rs)
		if err != nil {
			log.Printf("outbox: local progress for group %s: %v", g, err)
			advanced = rs
		}
		out = append(out, advanced...)
	}
	return out
}

// progress takes the stored sets of a group, replaces those in incoming,
// advances the bracket and returns incoming (advanced) plus every stored
// set that changed as a consequence.
func (s *Service) progress(ctx context.Context, groupID string, incoming []store.SetRow) ([]store.SetRow, error) {
	stored, err := s.store.GroupSets(ctx, groupID)
	if err != nil {
		return nil, err
	}
	rows := map[string]store.SetRow{}
	var order []string
	for _, r := range stored {
		rows[r.Identifier] = r
		order = append(order, r.Identifier)
	}
	isIncoming := map[string]bool{}
	for _, r := range incoming {
		if _, ok := rows[r.Identifier]; !ok {
			order = append(order, r.Identifier)
		}
		rows[r.Identifier] = r
		isIncoming[r.Identifier] = true
	}
	sets := make([]*startgg.SetFields, len(order))
	for i, ident := range order {
		var set startgg.SetFields
		if err := json.Unmarshal(rows[ident].Data, &set); err != nil {
			return nil, err
		}
		sets[i] = &set
	}
	changed := map[*startgg.SetFields]bool{}
	for _, c := range bracket.Progress(sets) {
		changed[c] = true
	}
	var out []store.SetRow
	for i, ident := range order {
		if !isIncoming[ident] && !changed[sets[i]] {
			continue
		}
		r := rows[ident]
		if changed[sets[i]] {
			data, err := json.Marshal(sets[i])
			if err != nil {
				return nil, err
			}
			r.Data = data
			r.State = deref(sets[i].State)
		}
		out = append(out, r)
	}
	return out, nil
}
