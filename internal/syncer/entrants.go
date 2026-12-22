package syncer

import (
	"context"
	"log"
	"time"

	"github.com/Dan-Bu/BetterStartGG/internal/startgg"
)

const (
	settingRoster = "roster"
	rosterEvery   = 10 * time.Minute
	// A player who logs in but is not in the roster triggers a refresh, at
	// most this often (late registrations).
	rosterRefreshMin = time.Minute
)

// Entrant is one entrant of a selected event and the start.gg users behind it.
type Entrant struct {
	EventID   string   `json:"eventId"`
	EntrantID string   `json:"entrantId"`
	Name      string   `json:"name"`
	UserIDs   []string `json:"userIds"`
}

// roster: event ID → entrants.
type roster map[string][]Entrant

// EntrantsOfUser returns the entrants a start.gg user plays as.
func (p *Poller) EntrantsOfUser(userID string) []Entrant {
	if userID == "" {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []Entrant
	for _, es := range p.roster {
		for _, e := range es {
			for _, u := range e.UserIDs {
				if u == userID {
					out = append(out, e)
				}
			}
		}
	}
	return out
}

// UsersOfEntrant returns the start.gg users playing as an entrant: one in
// singles, both members of a doubles team. Empty if unknown (anonymous
// entrants, or the roster is not loaded yet).
func (p *Poller) UsersOfEntrant(entrantID string) []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, es := range p.roster {
		for _, e := range es {
			if e.EntrantID == entrantID {
				return append([]string(nil), e.UserIDs...)
			}
		}
	}
	return nil
}

// RefreshRosterSoon reloads entrants in the background unless that happened
// very recently (a player logged in who is not known yet).
func (p *Poller) RefreshRosterSoon() {
	p.mu.Lock()
	if time.Since(p.rosterTried) < rosterRefreshMin {
		p.mu.Unlock()
		return
	}
	p.rosterTried = time.Now()
	p.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := p.loadRoster(startgg.WithPriority(ctx, startgg.PriorityInteractive)); err != nil {
			log.Printf("sync: entrants: %v", err)
		}
	}()
}

// loadRoster fetches the entrants of every selected event.
func (p *Poller) loadRoster(ctx context.Context) error {
	p.mu.Lock()
	events := append([]string(nil), p.cfg.EventIDs...)
	p.rosterTried = time.Now()
	p.mu.Unlock()

	r := roster{}
	for _, ev := range events {
		nodes, err := startgg.All(ctx, func(ctx context.Context, page int) ([]*startgg.EventEntrantsEventEntrantsEntrantConnectionNodesEntrant, startgg.PageInfo, error) {
			resp, err := startgg.EventEntrants(ctx, p.client, startgg.ID(ev), page, startgg.PerPage(7, 3))
			if err != nil || resp.Event == nil || resp.Event.Entrants == nil {
				return nil, startgg.PageInfo{}, err
			}
			c := resp.Event.Entrants
			info := startgg.PageInfo{}
			if c.PageInfo != nil {
				info.Total, info.TotalPages = deref(c.PageInfo.Total), deref(c.PageInfo.TotalPages)
			}
			return c.Nodes, info, nil
		})
		if err != nil {
			return err
		}
		for _, n := range nodes {
			if n == nil || n.Id == nil {
				continue
			}
			e := Entrant{EventID: ev, EntrantID: string(*n.Id), Name: deref(n.Name)}
			for _, part := range n.Participants {
				if part != nil && part.User != nil && part.User.Id != nil {
					e.UserIDs = append(e.UserIDs, string(*part.User.Id))
				}
			}
			r[ev] = append(r[ev], e)
		}
	}
	if err := p.store.SetJSONSetting(ctx, settingRoster, r); err != nil {
		return err
	}
	p.mu.Lock()
	p.roster, p.rosterAt = r, time.Now()
	p.mu.Unlock()
	return nil
}

// AddToRoster records a fresh registration right away (start.gg shows new
// entrants only after a while), so the player can report at once.
func (p *Poller) AddToRoster(e Entrant) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.roster == nil {
		p.roster = roster{}
	}
	for _, x := range p.roster[e.EventID] {
		if x.EntrantID == e.EntrantID {
			return
		}
	}
	p.roster[e.EventID] = append(p.roster[e.EventID], e)
}
