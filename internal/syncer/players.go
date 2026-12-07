package syncer

import (
	"context"
	"log"
	"sort"
	"strings"
	"time"

	"github.com/Dan-Bu/BetterStartGG/internal/startgg"
)

// start.gg cannot search users by gamer tag or email. For a local scene the
// people who show up have played the TO's earlier tournaments, so those
// tournaments' participants form a directory to search instead.

const (
	settingDirectory = "directory"
	directoryEvery   = 24 * time.Hour
	directoryMax     = 30 // most recent tournaments read
)

// Player is a start.gg user who took part in one of the TO's tournaments.
type Player struct {
	UserID   string `json:"userId"`
	Slug     string `json:"slug"` // user/abc123
	GamerTag string `json:"gamerTag"`
	Prefix   string `json:"prefix,omitempty"`
	Count    int    `json:"count"`  // tournaments played
	LastAt   int64  `json:"lastAt"` // start of the latest one
}

type directory struct {
	BuiltAt int64    `json:"builtAt"`
	Players []Player `json:"players"`
}

// DirectoryStatus tells the UI whether results may still be incomplete.
type DirectoryStatus struct {
	Players  []Player `json:"players"`
	Building bool     `json:"building"`
	Total    int      `json:"total"`
}

// SearchPlayers finds known players by gamer tag (case-insensitive, prefix
// matches first). The directory is (re)built in the background when missing
// or older than a day.
func (p *Poller) SearchPlayers(ctx context.Context, q string, limit int) DirectoryStatus {
	var d directory
	_ = p.store.JSONSetting(ctx, settingDirectory, &d)
	building := p.buildDirectorySoon(d)
	q = strings.ToLower(strings.TrimSpace(q))
	var hits []Player
	for _, pl := range d.Players {
		if q == "" || strings.Contains(strings.ToLower(pl.GamerTag), q) {
			hits = append(hits, pl)
		}
	}
	sort.SliceStable(hits, func(i, j int) bool {
		pi := strings.HasPrefix(strings.ToLower(hits[i].GamerTag), q)
		pj := strings.HasPrefix(strings.ToLower(hits[j].GamerTag), q)
		if pi != pj {
			return pi
		}
		if hits[i].Count != hits[j].Count {
			return hits[i].Count > hits[j].Count
		}
		return hits[i].LastAt > hits[j].LastAt
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	if hits == nil {
		hits = []Player{}
	}
	return DirectoryStatus{Players: hits, Building: building, Total: len(d.Players)}
}

func (p *Poller) buildDirectorySoon(d directory) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.dirBuilding {
		return true
	}
	if time.Since(time.Unix(d.BuiltAt, 0)) < directoryEvery || !p.hasToken() {
		return false
	}
	p.dirBuilding = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		if err := p.buildDirectory(startgg.WithPriority(ctx, startgg.PriorityBackground)); err != nil {
			log.Printf("sync: player directory: %v", err)
		}
		p.mu.Lock()
		p.dirBuilding = false
		p.mu.Unlock()
	}()
	return true
}

func (p *Poller) buildDirectory(ctx context.Context) error {
	ts, err := p.MyTournaments(ctx)
	if err != nil {
		return err
	}
	sort.Slice(ts, func(i, j int) bool { return ts[i].StartAt > ts[j].StartAt })
	if len(ts) > directoryMax {
		ts = ts[:directoryMax]
	}
	byUser := map[string]*Player{}
	for _, t := range ts {
		slug := t.Slug
		nodes, err := startgg.All(ctx, func(ctx context.Context, page int) ([]*startgg.TournamentPlayersTournamentParticipantsParticipantConnectionNodesParticipant, startgg.PageInfo, error) {
			resp, err := startgg.TournamentPlayers(ctx, p.client, &slug, page, startgg.PerPage(3, 4))
			if err != nil || resp.Tournament == nil || resp.Tournament.Participants == nil {
				return nil, startgg.PageInfo{}, err
			}
			conn := resp.Tournament.Participants
			var info startgg.PageInfo
			if conn.PageInfo != nil {
				info.Total, info.TotalPages = deref(conn.PageInfo.Total), deref(conn.PageInfo.TotalPages)
			}
			return conn.Nodes, info, nil
		})
		if err != nil {
			log.Printf("sync: players of %s: %v", slug, err)
			continue
		}
		for _, n := range nodes {
			if n == nil || n.User == nil || n.User.Id == nil {
				continue
			}
			id := string(*n.User.Id)
			pl := byUser[id]
			if pl == nil {
				pl = &Player{UserID: id, Slug: deref(n.User.Slug)}
				byUser[id] = pl
			}
			pl.Count++
			if t.StartAt >= pl.LastAt { // newest tag wins
				pl.LastAt = t.StartAt
				pl.GamerTag, pl.Prefix = deref(n.GamerTag), deref(n.Prefix)
			}
		}
	}
	d := directory{BuiltAt: time.Now().Unix()}
	for _, pl := range byUser {
		d.Players = append(d.Players, *pl)
	}
	return p.store.SetJSONSetting(ctx, settingDirectory, d)
}
