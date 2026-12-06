package syncer

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/Dan-Bu/BetterStartGG/internal/startgg"
)

// TournamentSummary is one entry in the setup page's tournament picker.
type TournamentSummary struct {
	ID           string `json:"id"`
	Slug         string `json:"slug"`
	Name         string `json:"name"`
	StartAt      int64  `json:"startAt"`
	EndAt        int64  `json:"endAt"`
	City         string `json:"city,omitempty"`
	NumAttendees int    `json:"numAttendees"`
	IsOwner      bool   `json:"isOwner"`
	// Recent marks tournaments set up on this BetterStartGG before but not
	// returned by start.gg (unpublished tournaments are never listed there).
	Recent   bool   `json:"recent,omitempty"`
	ImageURL string `json:"imageUrl,omitempty"`
}

// MyTournaments lists tournaments the logged-in user owns or administers:
// upcoming and running ones first (soonest first), then past ones (newest first).
// Tournaments set up here before are merged in, so unpublished ones (which
// start.gg leaves out) and an offline start still show something useful.
func (p *Poller) MyTournaments(ctx context.Context) ([]TournamentSummary, error) {
	recent := p.recentTournaments(ctx)
	if !p.hasToken() {
		if len(recent) > 0 {
			return recent, nil
		}
		return nil, errors.New("no start.gg login configured")
	}
	ctx = startgg.WithPriority(ctx, startgg.PriorityInteractive)
	var me string
	// A tournament node costs ~4 objects (tournament, owner, images, image).
	nodes, err := startgg.All(ctx, func(ctx context.Context, page int) ([]*startgg.MyAdminTournamentsCurrentUserTournamentsTournamentConnectionNodesTournament, startgg.PageInfo, error) {
		resp, err := startgg.MyAdminTournaments(ctx, p.client, page, startgg.PerPage(4, 5))
		if err != nil {
			return nil, startgg.PageInfo{}, err
		}
		u := resp.CurrentUser
		if u == nil || u.Tournaments == nil {
			return nil, startgg.PageInfo{}, nil
		}
		me = string(deref(u.Id))
		var info startgg.PageInfo
		if pi := u.Tournaments.PageInfo; pi != nil {
			info.Total, info.TotalPages = deref(pi.Total), deref(pi.TotalPages)
		}
		return u.Tournaments.Nodes, info, nil
	})
	if err != nil {
		if len(recent) > 0 && startgg.KindOf(err) == startgg.KindNetwork {
			return recent, nil // offline: show what we know
		}
		return nil, err
	}

	out := make([]TournamentSummary, 0, len(nodes))
	for _, n := range nodes {
		if n == nil {
			continue
		}
		t := TournamentSummary{
			ID:           string(deref(n.Id)),
			Slug:         deref(n.Slug),
			Name:         deref(n.Name),
			StartAt:      deref(n.StartAt),
			EndAt:        deref(n.EndAt),
			City:         deref(n.City),
			NumAttendees: deref(n.NumAttendees),
			IsOwner:      n.Owner != nil && string(deref(n.Owner.Id)) == me,
		}
		for _, img := range n.Images {
			if img != nil && deref(img.Url) != "" {
				t.ImageURL = deref(img.Url)
				break
			}
		}
		out = append(out, t)
	}
	seen := map[string]bool{}
	for _, t := range out {
		seen[t.ID] = true
	}
	for _, t := range recent {
		if !seen[t.ID] {
			out = append(out, t)
		}
	}
	sortTournaments(out, time.Now().Unix())
	return out, nil
}

func sortTournaments(ts []TournamentSummary, now int64) {
	current := func(t TournamentSummary) bool { return t.EndAt == 0 || t.EndAt >= now }
	sort.SliceStable(ts, func(i, j int) bool {
		a, b := ts[i], ts[j]
		if current(a) != current(b) {
			return current(a)
		}
		if current(a) {
			return a.StartAt < b.StartAt // next one first
		}
		return a.StartAt > b.StartAt // most recent past first
	})
}

const (
	settingRecent = "setup.recent"
	maxRecent     = 10
)

func (p *Poller) recentTournaments(ctx context.Context) []TournamentSummary {
	var list []TournamentSummary
	_ = p.store.JSONSetting(ctx, settingRecent, &list)
	for i := range list {
		list[i].Recent = true
	}
	return list
}

// rememberTournament records a tournament that was set up here (newest first).
func (p *Poller) rememberTournament(ctx context.Context, ov *Overview) error {
	if ov == nil || ov.Id == nil {
		return nil
	}
	t := TournamentSummary{
		ID:      string(*ov.Id),
		Slug:    deref(ov.Slug),
		Name:    deref(ov.Name),
		StartAt: deref(ov.StartAt),
		EndAt:   deref(ov.EndAt),
	}
	list := []TournamentSummary{t}
	for _, old := range p.recentTournaments(ctx) {
		if old.ID != t.ID && len(list) < maxRecent {
			old.Recent = false
			list = append(list, old)
		}
	}
	return p.store.SetJSONSetting(ctx, settingRecent, list)
}
