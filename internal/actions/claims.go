package actions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"time"

	"github.com/Dan-Bu/BetterStartGG/internal/startgg"
	"github.com/Dan-Bu/BetterStartGG/internal/store"
)

// Player bracket reports: a player reports their set, the result waits as a
// claim until the opponent confirms it (or reports the same result) or a TO
// confirms it. Only then does it go into the outbox and on to start.gg.
// A disagreement marks the claim disputed; a TO decides.

// Claim states.
const (
	ClaimPending  = "pending"
	ClaimDisputed = "disputed"
)

// What happened to a player's report.
const (
	ClaimWaiting = "waiting"  // the opponent (or a TO) has to confirm
	ClaimSent    = "sent"     // both agree: queued for start.gg
	ClaimDispute = "disputed" // the opponent reported something else
)

// ErrNotYours: the player is not in the set, or tries to confirm their own report.
var ErrNotYours = errors.New("not your set")

// Player is a logged-in start.gg user and the entrants they play as.
type Player struct {
	UserID   string
	Tag      string
	Entrants []string
}

func (s *Service) loadSet(ctx context.Context, groupID, ident string) (*startgg.SetFields, error) {
	row, err := s.store.GetSet(ctx, groupID, ident)
	if err != nil {
		return nil, fmt.Errorf("%w: set %s/%s not found", ErrInvalid, groupID, ident)
	}
	var set startgg.SetFields
	if err := json.Unmarshal(row.Data, &set); err != nil {
		return nil, err
	}
	return &set, nil
}

// entrantIn returns which of the player's entrants plays in the set.
func entrantIn(set *startgg.SetFields, p Player) string {
	for _, id := range entrantIDs(set) {
		if contains(p.Entrants, id) {
			return id
		}
	}
	return ""
}

// Claim records a player's result for their own set.
func (s *Service) Claim(ctx context.Context, actor Actor, p Player, groupID, ident string, rep ReportPayload) (string, error) {
	set, err := s.loadSet(ctx, groupID, ident)
	if err != nil {
		return "", err
	}
	mine := entrantIn(set, p)
	if mine == "" {
		return "", fmt.Errorf("%w: you can only report sets you play in", ErrNotYours)
	}
	rep.IsDQ, rep.Force = false, false // DQs and overrides are for TOs
	if err := validate(set, Request{Kind: KindReport, Report: &rep}); err != nil {
		return "", err
	}
	if rep.Scores != nil && !scoresAgree(rep) {
		return "", fmt.Errorf("%w: the winner must have won more games", ErrInvalid)
	}
	raw, _ := json.Marshal(rep)

	prev, err := s.store.Claim(ctx, groupID, ident)
	switch {
	case err == nil && prev.EntrantID != mine:
		// The opponent reported first: the same result confirms it.
		var theirs ReportPayload
		_ = json.Unmarshal(prev.Report, &theirs)
		if sameResult(theirs, rep) {
			merged := theirs
			if merged.Scores == nil {
				merged.Scores = rep.Scores
			}
			if _, err := s.Do(ctx, actor, Request{Kind: KindReport, GroupID: groupID, Identifier: ident, Report: &merged}); err != nil {
				return "", err
			}
			return ClaimSent, nil
		}
		prev.State, prev.DisputedBy = ClaimDisputed, p.Tag
		if err := s.store.SaveClaim(ctx, prev); err != nil {
			return "", err
		}
		s.publishClaims(ctx)
		return ClaimDispute, nil
	case err != nil && !errors.Is(err, store.ErrNotFound):
		return "", err
	}

	// First report, or the reporter changing their own report.
	c := store.SetClaim{
		GroupID: groupID, Identifier: ident, UserID: p.UserID, EntrantID: mine, Tag: p.Tag,
		Report: raw, State: ClaimPending, CreatedAt: time.Now().UnixMilli(),
	}
	if err := s.store.SaveClaim(ctx, c); err != nil {
		return "", err
	}
	_ = s.store.Audit(ctx, actor.Name, actor.Device, "claim", map[string]any{"groupId": groupID, "set": ident, "report": rep})
	s.publishClaims(ctx)
	return ClaimWaiting, nil
}

// ConfirmClaim answers a claim. The opponent (p, not a TO) confirms or
// disputes it; a TO (p nil) confirms it or throws it away. A confirmed
// claim is queued for start.gg as a normal report.
func (s *Service) ConfirmClaim(ctx context.Context, actor Actor, p *Player, groupID, ident string, ok bool) error {
	c, err := s.store.Claim(ctx, groupID, ident)
	if errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("%w: nothing to confirm for this set", ErrInvalid)
	}
	if err != nil {
		return err
	}
	if p != nil {
		set, err := s.loadSet(ctx, groupID, ident)
		if err != nil {
			return err
		}
		mine := entrantIn(set, *p)
		if mine == "" || mine == c.EntrantID {
			return fmt.Errorf("%w: only your opponent or a TO can confirm this", ErrNotYours)
		}
		if !ok {
			c.State, c.DisputedBy = ClaimDisputed, p.Tag
			if err := s.store.SaveClaim(ctx, c); err != nil {
				return err
			}
			_ = s.store.Audit(ctx, actor.Name, actor.Device, "claim-dispute", map[string]any{"groupId": groupID, "set": ident})
			s.publishClaims(ctx)
			return nil
		}
	} else if !ok {
		if _, err := s.store.DeleteClaim(ctx, groupID, ident); err != nil {
			return err
		}
		_ = s.store.Audit(ctx, actor.Name, actor.Device, "claim-reject", map[string]any{"groupId": groupID, "set": ident})
		s.publishClaims(ctx)
		return nil
	}
	var rep ReportPayload
	if err := json.Unmarshal(c.Report, &rep); err != nil {
		return err
	}
	_, err = s.Do(ctx, actor, Request{Kind: KindReport, GroupID: groupID, Identifier: ident, Report: &rep})
	return err
}

// Claims returns the open claims, dropping those that no longer fit their
// set (a result arrived another way, or the set was reset and refilled).
func (s *Service) Claims(ctx context.Context) []store.SetClaim {
	all, err := s.store.Claims(ctx)
	if err != nil {
		return []store.SetClaim{}
	}
	out := all[:0]
	for _, c := range all {
		set, err := s.loadSet(ctx, c.GroupID, c.Identifier)
		if err != nil || deref(set.State) == startgg.SetStateCompleted || !contains(entrantIDs(set), c.EntrantID) {
			_, _ = s.store.DeleteClaim(ctx, c.GroupID, c.Identifier)
			continue
		}
		out = append(out, c)
	}
	return out
}

func (s *Service) publishClaims(ctx context.Context) {
	s.hub.Publish("claims", s.Claims(ctx))
}

// dropClaim removes a set's claim once a TO reports or resets the set.
func (s *Service) dropClaim(ctx context.Context, groupID, ident string) {
	if gone, _ := s.store.DeleteClaim(ctx, groupID, ident); gone {
		s.publishClaims(ctx)
	}
}

// sameResult: same winner, and the same scores where both gave scores.
func sameResult(a, b ReportPayload) bool {
	if a.WinnerID != b.WinnerID {
		return false
	}
	if a.Scores == nil || b.Scores == nil {
		return true
	}
	return maps.Equal(a.Scores, b.Scores)
}

// scoresAgree: the winner has the most games.
func scoresAgree(r ReportPayload) bool {
	w, ok := r.Scores[r.WinnerID]
	if !ok {
		return false
	}
	for id, g := range r.Scores {
		if id != r.WinnerID && g >= w {
			return false
		}
	}
	return true
}
