package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/Dan-Bu/BetterStartGG/internal/series"
	"github.com/Dan-Bu/BetterStartGG/internal/startgg"
)

// Creating tournaments and events happens on start.gg (its API cannot);
// these endpoints do everything around it: suggest the next tournament of a
// series, find it once created, and add phases from a template.

func (s *Server) setupSeries(w http.ResponseWriter, r *http.Request) {
	mine, err := s.Poller.MyTournaments(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	ts := make([]series.Tournament, 0, len(mine))
	for _, t := range mine {
		ts = append(ts, series.Tournament{Slug: t.Slug, Name: t.Name, StartAt: t.StartAt})
	}
	out := series.Suggest(ts, time.Now())
	if out == nil {
		out = []series.Next{}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) setupFindTournament(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.Name) == "" {
		writeError(w, http.StatusBadRequest, "need a name")
		return
	}
	slug, err := s.Poller.FindMyTournament(startgg.WithPriority(r.Context(), startgg.PriorityInteractive), body.Name)
	if err != nil {
		startggError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"slug": slug}) // "" = not found yet
}

// PhaseSpec is one phase to create.
type PhaseSpec struct {
	Name        string `json:"name"`
	BracketType string `json:"bracketType"`
	GroupCount  int    `json:"groupCount"`
}

var bracketTypes = map[string]bool{
	"SINGLE_ELIMINATION": true, "DOUBLE_ELIMINATION": true, "ROUND_ROBIN": true, "SWISS": true,
}

func (s *Server) setupPhases(w http.ResponseWriter, r *http.Request) {
	var body struct {
		EventID string      `json:"eventId"`
		Phases  []PhaseSpec `json:"phases"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.EventID == "" || len(body.Phases) == 0 || len(body.Phases) > 10 {
		writeError(w, http.StatusBadRequest, "need eventId and 1-10 phases")
		return
	}
	for _, p := range body.Phases {
		if strings.TrimSpace(p.Name) == "" || !bracketTypes[p.BracketType] || p.GroupCount < 1 || p.GroupCount > 64 {
			writeError(w, http.StatusBadRequest, "each phase needs a name, a bracket type and 1-64 pools")
			return
		}
	}
	c, ok := s.client(w, r)
	if !ok {
		return
	}
	ctx := startgg.WithPriority(r.Context(), startgg.PriorityMutation)
	eid := startgg.ID(body.EventID)
	for _, p := range body.Phases {
		name, n, bt := p.Name, p.GroupCount, startgg.BracketType(p.BracketType)
		if _, err := startgg.UpsertPhase(ctx, c, nil, &eid, &name, &n, &bt); err != nil {
			startggError(w, err)
			return
		}
	}
	_ = s.Store.Audit(r.Context(), identityOf(r).Name, r.RemoteAddr, "add-phases", map[string]any{"eventId": body.EventID, "phases": body.Phases})
	s.reloadOverview(w, r)
}
