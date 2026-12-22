// Package syncer keeps the local store in step with start.gg: it polls the
// watched tournament's bracket groups, stores changes and broadcasts them to
// all connected devices.
package syncer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Dan-Bu/BetterStartGG/internal/live"
	"github.com/Dan-Bu/BetterStartGG/internal/startgg"
	"github.com/Dan-Bu/BetterStartGG/internal/store"
)

const (
	settingConfig   = "sync.config"
	settingOverview = "sync.overview"

	overviewEvery = time.Minute
	minInterval   = 10 * time.Second
	// Share of start.gg's 80 req/min the poller may use; the rest stays free
	// for reports and TO actions.
	pollBudgetPerMinute = 40
)

// Config selects what to watch.
type Config struct {
	TournamentSlug string   `json:"tournamentSlug"`
	EventIDs       []string `json:"eventIds"`
}

// Status is shown on every device (online banner, TO diagnostics).
type Status struct {
	HasToken       bool    `json:"hasToken"`
	Configured     bool    `json:"configured"`
	Online         bool    `json:"online"`
	LastSync       int64   `json:"lastSync"` // unix seconds of last successful poll
	LastError      string  `json:"lastError,omitempty"`
	WatchedGroups  int     `json:"watchedGroups"`
	PollSeconds    float64 `json:"pollSeconds"`
	RequestsUsed   int     `json:"requestsUsed"` // in the last 60 s
	RequestsQueued int     `json:"requestsQueued"`
}

// Overview is the cached tournament structure.
type Overview = startgg.TournamentOverviewTournament

// SetsEvent is broadcast when sets of a group change.
type SetsEvent struct {
	GroupID string            `json:"groupId"`
	Sets    []json.RawMessage `json:"sets"`
	// Identifiers of sets start.gg no longer has (the bracket changed shape).
	Removed []string `json:"removed,omitempty"`
}

// Poller syncs start.gg → store → devices.
type Poller struct {
	client *startgg.Client // nil without a token
	store  *store.Store
	hub    *live.Hub

	mu          sync.Mutex
	cfg         Config
	overview    *Overview
	overviewAt  time.Time
	roster      roster // entrants of the selected events
	rosterAt    time.Time
	rosterTried time.Time
	dirBuilding bool
	status      Status

	holds  map[string]time.Time // group ID → ignore polled sets until
	wake   chan struct{}
	filter RemoteFilter
	// hasToken reports whether a start.gg token is available right now
	// (developer token or a logged-in TO).
	hasToken func() bool
}

// New creates a Poller, restoring config and cached overview from the store.
// client may be nil (no start.gg login yet): the poller then stays idle.
func New(ctx context.Context, client *startgg.Client, st *store.Store, hub *live.Hub) *Poller {
	p := &Poller{client: client, store: st, hub: hub, wake: make(chan struct{}, 1), holds: map[string]time.Time{}}
	_ = st.JSONSetting(ctx, settingConfig, &p.cfg)
	var ov Overview
	if err := st.JSONSetting(ctx, settingOverview, &ov); err == nil {
		p.overview = &ov
	}
	_ = st.JSONSetting(ctx, settingRoster, &p.roster)
	p.hasToken = func() bool { return client != nil }
	p.status.Configured = p.cfg.TournamentSlug != ""
	if p.overview != nil {
		_ = p.rememberTournament(ctx, p.overview)
	}
	return p
}

var slugRe = regexp.MustCompile(`tournament/[a-z0-9-_]+`)

// NormalizeSlug accepts a start.gg tournament URL or slug and returns
// "tournament/<name>".
func NormalizeSlug(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if m := slugRe.FindString(s); m != "" {
		return m, nil
	}
	if s != "" && !strings.ContainsAny(s, "/ ?#") {
		return "tournament/" + s, nil
	}
	return "", fmt.Errorf("not a start.gg tournament link: %q", s)
}

// LoadTournament fetches a tournament's structure (for the setup page)
// without changing what is watched.
func (p *Poller) LoadTournament(ctx context.Context, slugOrURL string) (*Overview, error) {
	if !p.hasToken() {
		return nil, errors.New("log in as TO first (step 1 above)")
	}
	slug, err := NormalizeSlug(slugOrURL)
	if err != nil {
		return nil, err
	}
	resp, err := startgg.TournamentOverview(startgg.WithPriority(ctx, startgg.PriorityInteractive), p.client, slug)
	if err != nil {
		return nil, err
	}
	if resp.Tournament == nil {
		return nil, fmt.Errorf("tournament %s not found (or not visible to this account)", slug)
	}
	return resp.Tournament, nil
}

// Configure sets what to watch, validates it against start.gg and wakes the poller.
func (p *Poller) Configure(ctx context.Context, cfg Config) (*Overview, error) {
	ov, err := p.LoadTournament(ctx, cfg.TournamentSlug)
	if err != nil {
		return nil, err
	}
	cfg.TournamentSlug = deref(ov.Slug)
	if err := p.store.SetJSONSetting(ctx, settingConfig, cfg); err != nil {
		return nil, err
	}
	if err := p.store.SetJSONSetting(ctx, settingOverview, ov); err != nil {
		return nil, err
	}
	if err := p.rememberTournament(ctx, ov); err != nil {
		return nil, err
	}
	p.mu.Lock()
	p.cfg = cfg
	p.overview = ov
	p.overviewAt = time.Now()
	p.rosterAt = time.Time{} // events may have changed: reload entrants
	p.status.Configured = true
	p.mu.Unlock()
	p.hub.Publish("tournament", p.Snapshot())
	p.Wake()
	return ov, nil
}

// TournamentSnapshot is what devices need to render navigation.
type TournamentSnapshot struct {
	Config   Config    `json:"config"`
	Overview *Overview `json:"overview"`
}

// Snapshot returns the current config and cached overview.
func (p *Poller) Snapshot() TournamentSnapshot {
	p.mu.Lock()
	defer p.mu.Unlock()
	return TournamentSnapshot{Config: p.cfg, Overview: p.overview}
}

// Status returns the current sync status.
func (p *Poller) Status() Status {
	p.mu.Lock()
	s := p.status
	p.mu.Unlock()
	s.HasToken = p.hasToken()
	if p.client != nil {
		s.RequestsUsed, s.RequestsQueued = p.client.Limiter().Stats()
	}
	return s
}

// Wake triggers a poll cycle now.
func (p *Poller) Wake() {
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

// Run polls until ctx is cancelled.
func (p *Poller) Run(ctx context.Context) {
	for {
		interval := p.cycle(ctx)
		select {
		case <-ctx.Done():
			return
		case <-p.wake:
		case <-time.After(interval):
		}
	}
}

// cycle runs one poll round and returns how long to wait before the next.
func (p *Poller) cycle(ctx context.Context) time.Duration {
	if !p.hasToken() {
		return time.Minute
	}
	p.mu.Lock()
	cfg := p.cfg
	needOverview := cfg.TournamentSlug != "" && (p.overview == nil || time.Since(p.overviewAt) > overviewEvery)
	needRoster := len(cfg.EventIDs) > 0 && time.Since(p.rosterAt) > rosterEvery
	p.mu.Unlock()
	if cfg.TournamentSlug == "" {
		return time.Minute
	}

	if needOverview {
		if ov, err := p.LoadTournament(startgg.WithPriority(ctx, startgg.PriorityBackground), cfg.TournamentSlug); err != nil {
			p.fail(err)
		} else {
			_ = p.store.SetJSONSetting(ctx, settingOverview, ov)
			p.mu.Lock()
			p.overview, p.overviewAt = ov, time.Now()
			p.mu.Unlock()
			p.hub.Publish("tournament", p.Snapshot())
		}
	}

	if needRoster {
		if err := p.loadRoster(startgg.WithPriority(ctx, startgg.PriorityBackground)); err != nil {
			log.Printf("sync: entrants: %v", err)
		}
	}

	groups := p.watchedGroups()
	interval := minInterval
	if n := len(groups); n > 0 {
		if d := time.Duration(n) * time.Minute / pollBudgetPerMinute; d > interval {
			interval = d
		}
	}
	p.mu.Lock()
	p.status.WatchedGroups = len(groups)
	p.status.PollSeconds = interval.Seconds()
	p.mu.Unlock()

	ok := true
	for _, g := range groups {
		if err := p.SyncGroup(ctx, g, startgg.PriorityBackground); err != nil {
			p.fail(err)
			ok = false
			if startgg.KindOf(err) == startgg.KindNetwork {
				break // offline: don't burn through every group
			}
		}
	}
	if ok {
		p.succeed()
	}
	p.hub.Publish("status", p.Status())
	return interval
}

// watchedGroups lists phase group IDs of the selected events.
func (p *Poller) watchedGroups() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.overview == nil {
		return nil
	}
	selected := map[string]bool{}
	for _, id := range p.cfg.EventIDs {
		selected[id] = true
	}
	var out []string
	for _, e := range p.overview.Events {
		if e == nil || e.Id == nil || !selected[string(*e.Id)] {
			continue
		}
		for _, ph := range e.Phases {
			if ph == nil || ph.PhaseGroups == nil {
				continue
			}
			for _, g := range ph.PhaseGroups.Nodes {
				if g != nil && g.Id != nil {
					out = append(out, string(*g.Id))
				}
			}
		}
	}
	return out
}

// Cost of one set in PhaseGroupSets: set, station, 2 slots × (slot, seed,
// entrant, standing, stats, score). Overhead: group, connection, pageInfo.
var setsPerPage = startgg.PerPage(14, 5)

// SyncGroup fetches all sets of a phase group and stores/broadcasts changes.
func (p *Poller) SyncGroup(ctx context.Context, groupID string, prio startgg.Priority) error {
	nodes, err := p.fetchGroup(startgg.WithPriority(ctx, prio), groupID)
	if errors.Is(err, errGroupGone) {
		// start.gg rebuilt the phase (e.g. pools redone after players were
		// removed): the new groups come with the tournament structure.
		p.reloadOverviewSoon()
		return nil
	}
	if err != nil {
		return err
	}
	// start.gg briefly returns no sets right after a group starts (read lag).
	// Never treat an empty answer as "all sets deleted".
	if len(nodes) == 0 {
		return nil
	}
	if err := p.StoreSets(ctx, groupID, nodes); err != nil || p.held(groupID) {
		return err
	}
	// A full read: sets start.gg no longer has are gone (the bracket was
	// rebuilt, e.g. a player joined). Left in place they'd float loose in
	// the bracket view.
	keep := make([]string, 0, len(nodes))
	for _, n := range nodes {
		if n != nil && n.Identifier != nil {
			keep = append(keep, *n.Identifier)
		}
	}
	gone, err := p.store.PruneSets(ctx, groupID, keep)
	if err != nil {
		return err
	}
	if len(gone) > 0 {
		p.hub.Publish("sets", &SetsEvent{GroupID: groupID, Removed: gone})
	}
	return nil
}

// errGroupGone: start.gg no longer has the phase group.
var errGroupGone = errors.New("phase group no longer exists on start.gg")

// reloadOverviewSoon makes the next poll round fetch the tournament
// structure again (at most every 15 s, in case start.gg lags behind).
func (p *Poller) reloadOverviewSoon() {
	p.mu.Lock()
	stale := time.Since(p.overviewAt) > 15*time.Second
	if stale {
		p.overviewAt = time.Time{}
	}
	p.mu.Unlock()
	if stale {
		p.Wake()
	}
}

// SetIDs fetches the current start.gg set IDs of a group by identifier,
// without storing anything. Used to swap preview IDs for real ones once a
// group has started.
func (p *Poller) SetIDs(ctx context.Context, groupID string) (map[string]startgg.ID, error) {
	nodes, err := p.fetchGroup(ctx, groupID)
	if err != nil {
		return nil, err
	}
	ids := make(map[string]startgg.ID, len(nodes))
	for _, n := range nodes {
		if n.Identifier != nil && n.Id != nil {
			ids[*n.Identifier] = *n.Id
		}
	}
	return ids, nil
}

func (p *Poller) fetchGroup(ctx context.Context, groupID string) ([]*startgg.SetFields, error) {
	return startgg.All(ctx, func(ctx context.Context, page int) ([]*startgg.SetFields, startgg.PageInfo, error) {
		resp, err := startgg.PhaseGroupSets(ctx, p.client, startgg.ID(groupID), page, setsPerPage, nil)
		if err != nil {
			return nil, startgg.PageInfo{}, err
		}
		if resp.PhaseGroup == nil {
			return nil, startgg.PageInfo{}, errGroupGone
		}
		if resp.PhaseGroup.Sets == nil {
			return nil, startgg.PageInfo{}, nil
		}
		conn := resp.PhaseGroup.Sets
		var info startgg.PageInfo
		if conn.PageInfo != nil {
			info.Total, info.TotalPages = deref(conn.PageInfo.Total), deref(conn.PageInfo.TotalPages)
		}
		out := make([]*startgg.SetFields, 0, len(conn.Nodes))
		for _, n := range conn.Nodes {
			if n != nil {
				out = append(out, &n.SetFields)
			}
		}
		return out, info, nil
	})
}

// RemoteFilter inspects sets coming from start.gg before they are stored and
// returns the ones that may be stored. The outbox uses it to keep sets with
// open local actions from being overwritten (and to detect conflicts).
type RemoteFilter func(ctx context.Context, rows []store.SetRow) []store.SetRow

// SetTokenCheck replaces the "is there a token" test (client set but the
// token comes from logins).
func (p *Poller) SetTokenCheck(f func() bool) { p.hasToken = f }

// SetRemoteFilter installs the filter (call before Run).
func (p *Poller) SetRemoteFilter(f RemoteFilter) { p.filter = f }

// StoreSets saves sets polled from start.gg and broadcasts the ones that
// changed. groupID is used for sets that don't name their group.
func (p *Poller) StoreSets(ctx context.Context, groupID string, sets []*startgg.SetFields) error {
	if p.held(groupID) {
		return nil
	}
	rows, err := toRows(groupID, sets)
	if err != nil {
		return err
	}
	if p.filter != nil {
		rows = p.filter(ctx, rows)
	}
	changed, err := p.store.UpsertSets(ctx, rows)
	if err != nil {
		return err
	}
	p.PublishSets(changed)
	return nil
}

// StoreAuthoritative saves sets returned by a successful mutation: they are
// the newest truth, so they replace local rows unconditionally.
func (p *Poller) StoreAuthoritative(ctx context.Context, groupID string, sets []*startgg.SetFields) error {
	rows, err := toRows(groupID, sets)
	if err != nil {
		return err
	}
	// Other sets in the answer may still have actions of their own waiting.
	if p.filter != nil {
		rows = p.filter(ctx, rows)
	}
	for _, r := range rows {
		if err := p.store.PutSet(ctx, r); err != nil {
			return err
		}
	}
	p.PublishSets(rows)
	return nil
}

// PublishSets broadcasts changed sets, one event per phase group.
func (p *Poller) PublishSets(rows []store.SetRow) {
	byGroup := map[string]*SetsEvent{}
	var order []string
	for _, r := range rows {
		ev := byGroup[r.GroupID]
		if ev == nil {
			ev = &SetsEvent{GroupID: r.GroupID}
			byGroup[r.GroupID] = ev
			order = append(order, r.GroupID)
		}
		ev.Sets = append(ev.Sets, r.Data)
	}
	for _, g := range order {
		p.hub.Publish("sets", byGroup[g])
	}
}

// ReportResult lets other components (the outbox) update online status.
func (p *Poller) ReportResult(err error) {
	if err == nil {
		p.succeed()
	} else {
		p.fail(err)
	}
	p.hub.Publish("status", p.Status())
}

func toRows(groupID string, sets []*startgg.SetFields) ([]store.SetRow, error) {
	rows := make([]store.SetRow, 0, len(sets))
	for _, s := range sets {
		if s == nil {
			continue
		}
		row, err := toRow(groupID, s)
		if err != nil {
			return nil, err
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func toRow(groupID string, s *startgg.SetFields) (store.SetRow, error) {
	if s.PhaseGroup != nil && s.PhaseGroup.Id != nil && *s.PhaseGroup.Id != "" {
		groupID = string(*s.PhaseGroup.Id)
	}
	data, err := json.Marshal(s)
	if err != nil {
		return store.SetRow{}, err
	}
	id := string(deref(s.Id))
	ident := deref(s.Identifier)
	if ident == "" {
		ident = id
	}
	return store.SetRow{
		GroupID:    groupID,
		Identifier: ident,
		ID:         id,
		State:      deref(s.State),
		UpdatedAt:  deref(s.UpdatedAt),
		Data:       data,
	}, nil
}

func (p *Poller) fail(err error) {
	log.Printf("sync: %v", err)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.status.LastError = err.Error()
	if startgg.KindOf(err) == startgg.KindNetwork {
		p.status.Online = false
	}
}

func (p *Poller) succeed() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.status.Online = true
	p.status.LastError = ""
	p.status.LastSync = time.Now().Unix()
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

// Hold ignores polled sets of a group for d, then fetches it again. Used
// after changes start.gg applies at once but reads back only after a delay
// (seeding): the local version shown meanwhile must not be overwritten by
// the stale one.
func (p *Poller) Hold(groupID string, d time.Duration) {
	p.mu.Lock()
	p.holds[groupID] = time.Now().Add(d)
	p.mu.Unlock()
	time.AfterFunc(d+time.Second, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := p.SyncGroup(ctx, groupID, startgg.PriorityInteractive); err != nil {
			log.Printf("sync: refresh after hold: %v", err)
		}
	})
}

func (p *Poller) held(groupID string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	until, ok := p.holds[groupID]
	if ok && time.Now().After(until) {
		delete(p.holds, groupID)
		return false
	}
	return ok
}

// ReloadOverview fetches the tournament structure now (after the TO changed
// it, e.g. added a station) and broadcasts it.
func (p *Poller) ReloadOverview(ctx context.Context) error {
	p.mu.Lock()
	slug := p.cfg.TournamentSlug
	p.mu.Unlock()
	if slug == "" {
		return errors.New("no tournament selected")
	}
	ov, err := p.LoadTournament(ctx, slug)
	if err != nil {
		return err
	}
	if err := p.store.SetJSONSetting(ctx, settingOverview, ov); err != nil {
		return err
	}
	p.mu.Lock()
	p.overview, p.overviewAt = ov, time.Now()
	p.mu.Unlock()
	p.hub.Publish("tournament", p.Snapshot())
	return nil
}

// WatchedGroups returns the phase groups of the selected events.
func (p *Poller) WatchedGroups() []string { return p.watchedGroups() }
